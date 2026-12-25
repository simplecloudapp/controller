// Package serverhost handles host liveness and controller-directed version updates.
package serverhost

import (
	"context"
	"controller-v2/internal/dbscope"
	"controller-v2/internal/logger"
	"controller-v2/internal/nats"
	"controller-v2/internal/networkscope"
	"controller-v2/internal/wideevent"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	controllerv2 "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	natsgo "github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const serverhostAppSlug = "serverhost"

// KeepAliveSubscriber records serverhost keep-alives received over NATS.
type KeepAliveSubscriber struct {
	natsManager  *nats.ConnectionManager
	scopeFactory networkscope.Factory
}

// NewKeepAliveSubscriber creates a subscriber for serverhost keep-alive messages.
func NewKeepAliveSubscriber(natsManager *nats.ConnectionManager, scopeFactory networkscope.Factory) *KeepAliveSubscriber {
	return &KeepAliveSubscriber{
		natsManager:  natsManager,
		scopeFactory: scopeFactory,
	}
}

func extractServerID(subject string) (networkID string, serverhostID string, ok bool) {
	parts := strings.Split(subject, ".")
	// Expected format: networkId.internal.serverhost.serverhostId.keep-alive
	if len(parts) == 5 && parts[1] == "internal" && parts[2] == "serverhost" && parts[4] == "keep-alive" {
		return parts[0], parts[3], true
	}
	return "", "", false
}

// Subscribe registers the queue subscription for serverhost keep-alive messages.
func (s *KeepAliveSubscriber) Subscribe(ctx context.Context) error {
	if ctx == nil {
		return errors.New("nil context")
	}

	_, err := s.natsManager.QueueSubscribe("*.internal.serverhost.*.keep-alive", "controller-keepalive-handlers",
		wideevent.WrapNATSHandlerWithContext(ctx, "*.internal.serverhost.*.keep-alive", "controller-keepalive-handlers", "serverhost_keepalive", s.handleKeepAlive()))
	if err != nil {
		logger.ErrorWithError("Failed to subscribe to NATS subject", err)
		return err
	}

	logger.Info("Successfully subscribed to *.internal.serverhost.*.keep-alive")
	return nil
}

func (s *KeepAliveSubscriber) handleKeepAlive() wideevent.NATSHandlerFunc {
	return func(ctx context.Context, msg *natsgo.Msg) error {
		networkID, serverhostID, ok := extractServerID(msg.Subject)
		if !ok {
			return fmt.Errorf("invalid subject format: %s", msg.Subject)
		}

		scope, err := s.scopeFactory.ForNetwork(networkID)
		if err != nil {
			respErr := sendKeepAliveResponse(msg, false, "")
			return errors.Join(err, respErr)
		}

		scoped := keepAliveScopedRequest{
			scope: scope,
		}
		return scoped.handle(ctx, msg, serverhostID)
	}
}

type keepAliveScopedRequest struct {
	scope networkscope.NetworkScope
}

func (s *keepAliveScopedRequest) handle(ctx context.Context, msg *natsgo.Msg, serverhostID string) error {
	if event := wideevent.FromContext(ctx); event != nil {
		event.MessageType = "ServerhostKeepAliveRequest"
		event.NetworkID = s.scope.NetworkID()
		event.ServerhostID = serverhostID
	}

	serverhostUUID, err := uuid.Parse(serverhostID)
	if err != nil {
		respErr := sendKeepAliveResponse(msg, false, "")
		return errors.Join(fmt.Errorf("parse serverhost ID %q: %w", serverhostID, err), respErr)
	}

	serverhostIDPg := pgtype.UUID{
		Bytes: serverhostUUID,
		Valid: true,
	}
	queries := s.scope.Queries()

	_, err = queries.GetServerhost(ctx, serverhostIDPg)
	if err != nil {
		respErr := sendKeepAliveResponse(msg, false, "")
		return errors.Join(fmt.Errorf("get serverhost %s: %w", serverhostID, err), respErr)
	}

	var keepAliveRequest controllerv2.ServerhostKeepAliveRequest
	if err := proto.Unmarshal(msg.Data, &keepAliveRequest); err != nil {
		respErr := sendKeepAliveResponse(msg, false, "")
		return errors.Join(fmt.Errorf("unmarshal keep-alive request: %w", err), respErr)
	}

	startedAtTime := time.Unix(
		keepAliveRequest.StartedAt/1000,           // seconds
		(keepAliveRequest.StartedAt%1000)*1000000, // remaining millis to nanos
	)

	resourceSpecs := normalizedResourceSpecs(keepAliveRequest.ResourceSpecs)
	serverhost, err := queries.UpdateServerhostKeepAlive(ctx, serverhostIDPg, pgtype.Timestamptz{
		Time:  startedAtTime,
		Valid: true,
	}, keepAliveRequest.CurrentVersion, normalizedJavaVersions(keepAliveRequest.InstalledJavaVersions), resourceSpecs)
	if err != nil {
		respErr := sendKeepAliveResponse(msg, false, "")
		return errors.Join(fmt.Errorf("update serverhost keep-alive for %s: %w", serverhostID, err), respErr)
	}

	needsUpdate, targetedVersion := checkForUpdate(serverhost.TargetedVersion, keepAliveRequest.CurrentVersion)
	if event := wideevent.FromContext(ctx); event != nil {
		event.Add(
			zap.String("current_version", keepAliveRequest.CurrentVersion),
			zap.Int32s("installed_java_versions", serverhost.InstalledJavaVersions),
			zap.Bool("needs_update", needsUpdate),
			zap.String("targeted_version", targetedVersion),
		)
		if !serverhost.DeactivatedAt.Valid {
			event.Add(zap.Bool("serverhost_active", true))
		}
	}

	if err := sendKeepAliveResponse(msg, needsUpdate, targetedVersion); err != nil {
		return err
	}

	return nil
}

func checkForUpdate(targetedVersion pgtype.Text, currentVersion string) (needsUpdate bool, updateVersion string) {
	if !targetedVersion.Valid || targetedVersion.String == "" || currentVersion == "" {
		return false, ""
	}

	return currentVersion != targetedVersion.String, targetedVersion.String
}

func normalizedJavaVersions(versions []int32) []int32 {
	if len(versions) == 0 {
		return []int32{}
	}

	normalized := slices.Clone(versions)
	slices.Sort(normalized)
	normalized = slices.Compact(normalized)

	lastValid := 0
	for _, version := range normalized {
		if version > 0 {
			normalized[lastValid] = version
			lastValid++
		}
	}
	return normalized[:lastValid]
}

func normalizedResourceSpecs(specs *controllerv2.ServerhostResourceSpecs) dbscope.ServerhostResourceSpecs {
	if specs == nil {
		return dbscope.ServerhostResourceSpecs{}
	}

	totalDiskSpace := positiveInt8(specs.TotalDiskSpaceBytes)
	availableDiskSpace := nonNegativeInt8(specs.AvailableDiskSpaceBytes)
	if totalDiskSpace.Valid && availableDiskSpace.Valid && availableDiskSpace.Int64 > totalDiskSpace.Int64 {
		availableDiskSpace = pgtype.Int8{}
	}

	return dbscope.ServerhostResourceSpecs{
		Reported:                true,
		TotalMemoryBytes:        positiveInt8(specs.TotalMemoryBytes),
		TotalDiskSpaceBytes:     totalDiskSpace,
		AvailableDiskSpaceBytes: availableDiskSpace,
		OperatingSystem:         normalizedText(specs.OperatingSystem),
		OperatingSystemVersion:  normalizedText(specs.OperatingSystemVersion),
		Architecture:            normalizedText(specs.Architecture),
	}
}

func positiveInt8(value int64) pgtype.Int8 {
	if value <= 0 {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: value, Valid: true}
}

func nonNegativeInt8(value int64) pgtype.Int8 {
	if value < 0 {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: value, Valid: true}
}

func normalizedText(value string) pgtype.Text {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: trimmed, Valid: true}
}

func sendKeepAliveResponse(msg *natsgo.Msg, needsUpdate bool, updateVersion string) error {
	if msg.Reply == "" {
		return fmt.Errorf("no reply subject set for keep-alive response")
	}

	response := &controllerv2.ServerhostKeepAliveResponse{
		NeedsUpdate:   needsUpdate,
		UpdateVersion: updateVersion,
	}

	data, err := proto.Marshal(response)
	if err != nil {
		return fmt.Errorf("marshal keep-alive response: %w", err)
	}

	if err := msg.Respond(data); err != nil {
		return fmt.Errorf("send keep-alive response: %w", err)
	}

	return nil
}

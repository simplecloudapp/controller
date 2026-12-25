//go:build integration && smoke

package smoke

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"controller-v2/internal/networkpassword"
	"controller-v2/internal/testsupport"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	scenarioTimeout = 30 * time.Second
	pollInterval    = 20 * time.Millisecond
)

type networkCredential struct {
	networkID string
	password  string
}

func cloneDatabase(t *testing.T) *testsupport.Database {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), scenarioTimeout)
	defer cancel()
	database, cleanup, err := suite.environment.CloneDatabase(ctx)
	if err != nil {
		t.Fatalf("clone migrated smoke database: %v", err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Errorf("drop cloned smoke database: %v", err)
		}
	})
	return database
}

func seedBootstrapCredential(
	ctx context.Context,
	database testsupport.DBTX,
) (networkCredential, error) {
	credential := networkCredential{
		networkID: uuid.NewString(),
		password:  "release-smoke-bootstrap",
	}
	if _, err := database.Exec(
		ctx,
		"INSERT INTO mc_networks (id, name) VALUES ($1, 'release-smoke-bootstrap')",
		credential.networkID,
	); err != nil {
		return networkCredential{}, fmt.Errorf("insert bootstrap network: %w", err)
	}
	if _, err := database.Exec(
		ctx,
		`INSERT INTO mc_network_passwords (mc_network_id, password_hash, password_sha256, name)
		 VALUES ($1, '', $2, 'release-smoke-bootstrap')`,
		credential.networkID,
		networkpassword.Hash(credential.password),
	); err != nil {
		return networkCredential{}, fmt.Errorf("insert bootstrap password: %w", err)
	}
	return credential, nil
}

// seedLeaderAssignmentPrerequisites inserts only the unassigned network and
// active serverhost rows required to make the network eligible for leader work.
// The assignment itself remains unset so the production leader tick is the
// behavior under test.
func seedLeaderAssignmentPrerequisites(
	ctx context.Context,
	database testsupport.DBTX,
	name string,
) (networkID string, serverhostID string, err error) {
	networkID = uuid.NewString()
	serverhostID = uuid.NewString()
	if _, err := database.Exec(
		ctx,
		"INSERT INTO mc_networks (id, name) VALUES ($1, $2)",
		networkID,
		name,
	); err != nil {
		return "", "", fmt.Errorf("insert assignable network: %w", err)
	}
	if _, err := database.Exec(
		ctx,
		`INSERT INTO serverhosts
		 (id, mc_network_id, host_name, maximum_memory, last_keep_alive,
		  serverhost_gateway_slug)
		 VALUES ($1, $2, $3, 4096, NOW(), $4)`,
		serverhostID,
		networkID,
		name+"-host",
		serverhostID,
	); err != nil {
		return "", "", fmt.Errorf("insert active serverhost: %w", err)
	}
	return networkID, serverhostID, nil
}

func requestJSON(
	ctx context.Context,
	method string,
	url string,
	headers map[string]string,
	body any,
	wantStatus int,
	out any,
) error {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
		payload = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, payload)
	if err != nil {
		return fmt.Errorf("create %s %s request: %w", method, url, err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Errorf("execute %s %s: %w", method, url, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return fmt.Errorf("read %s %s response: %w", method, url, err)
	}
	if response.StatusCode != wantStatus {
		return fmt.Errorf(
			"%s %s status = %d; want %d; body=%s",
			method, url, response.StatusCode, wantStatus, data,
		)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s %s response %q: %w", method, url, data, err)
		}
	}
	return nil
}

func scopedHeaders(credential networkCredential) map[string]string {
	return map[string]string{
		"X-Network-ID":         credential.networkID,
		"X-Network-Credential": credential.password,
	}
}

func await(
	ctx context.Context,
	description string,
	check func() (bool, error),
) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	var lastErr error
	for {
		ok, err := check()
		if ok {
			return nil
		}
		if err != nil {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: last error: %v: %w", description, lastErr, ctx.Err())
		case <-ticker.C:
		}
	}
}

func waitForServerState(
	ctx context.Context,
	database testsupport.DBTX,
	serverID string,
	want string,
) error {
	var got string
	err := await(ctx, "wait for server state "+want, func() (bool, error) {
		err := database.QueryRow(
			ctx,
			"SELECT state FROM servers WHERE id = $1",
			serverID,
		).Scan(&got)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return got == want, err
	})
	if err != nil {
		return fmt.Errorf("%w (last state %q)", err, got)
	}
	return nil
}

func waitForEphemeralServerDeletionAfterCleanup(
	ctx context.Context,
	database testsupport.DBTX,
	serverID string,
) error {
	return await(ctx, "wait for ephemeral server deletion after cleanup", func() (bool, error) {
		var found string
		err := database.QueryRow(
			ctx,
			"SELECT id::text FROM servers WHERE id = $1",
			serverID,
		).Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return true, nil
		}
		return false, err
	})
}

func waitForAssignedController(
	ctx context.Context,
	database testsupport.DBTX,
	networkID string,
) (string, error) {
	var assigned *string
	err := await(ctx, "wait for network assignment", func() (bool, error) {
		err := database.QueryRow(
			ctx,
			"SELECT assigned_controller_id FROM mc_networks WHERE id = $1",
			networkID,
		).Scan(&assigned)
		return assigned != nil && *assigned != "", err
	})
	if err != nil {
		return "", err
	}
	return *assigned, nil
}

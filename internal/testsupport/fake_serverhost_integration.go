//go:build integration

package testsupport

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

// FakeServerhost stands in only at the serverhost NATS protocol boundary.
// Subjects come from internal/communicator and cmd/main.go, and payloads come
// from the generated controller protobufs. It does not model serverhost,
// process, filesystem, or Minecraft behavior. If cross-system behavior differs,
// this fake is wrong and must be corrected from the upstream protocol.
type FakeServerhost struct {
	nc       *natsgo.Conn
	identity ServerhostIdentity
	cancel   context.CancelFunc

	mu            sync.Mutex
	closed        bool
	nextSequence  uint64
	commands      []ServerhostCommand
	scripts       map[ServerhostCommandKind][]ServerhostBehavior
	changed       chan struct{}
	subscriptions []*natsgo.Subscription
}

// ServerhostIdentity identifies the exact subjects owned by a fake.
type ServerhostIdentity struct {
	NetworkID    string
	ServerhostID string
	ServerID     string
}

// ServerhostCommandKind identifies a controller-to-serverhost command.
type ServerhostCommandKind uint8

const (
	ServerhostCommandStart ServerhostCommandKind = iota + 1
	ServerhostCommandStop
	ServerhostCommandManualWorkflow
)

// ServerhostCommand records one decoded command and its NATS metadata.
type ServerhostCommand struct {
	Sequence       uint64
	Kind           ServerhostCommandKind
	Subject        string
	Reply          string
	Payload        []byte
	Start          *pb.StartServerRequest
	Stop           *ServerhostStopCommand
	ManualWorkflow *pb.ExecuteManualWorkflowRequest
	DecodeError    error
}

// ServerhostStopCommand represents the production stop wire contract. The
// controller sends an empty payload, so the server ID is derived from the exact
// subscribed subject rather than inventing a protobuf message on the wire.
type ServerhostStopCommand struct {
	ServerID string
	Payload  []byte
}

// ServerhostBehavior decides how the fake responds after recording a command.
type ServerhostBehavior func(context.Context, ServerhostCommand) ServerhostReply

// ServerhostReplyMode selects a protocol-level reply.
type ServerhostReplyMode uint8

const (
	ServerhostReplySuccess ServerhostReplyMode = iota + 1
	ServerhostReplyRejected
	ServerhostReplyExecutionFailure
	ServerhostReplyMalformed
	ServerhostReplyNone
)

// ServerhostReply is returned by a scripted behavior.
type ServerhostReply struct {
	Mode         ServerhostReplyMode
	ErrorMessage string
	DurationMS   int64
}

// StartFakeServerhost subscribes to the exact controller command subjects and
// flushes the real NATS connection before returning.
func StartFakeServerhost(t testing.TB, nc *natsgo.Conn, identity ServerhostIdentity) *FakeServerhost {
	t.Helper()
	fake, err := newFakeServerhost(nc, identity)
	if err != nil {
		t.Fatalf("start fake serverhost: %v", err)
	}
	t.Cleanup(func() {
		if err := fake.Close(); err != nil {
			t.Errorf("close fake serverhost: %v", err)
		}
	})
	return fake
}

func newFakeServerhost(nc *natsgo.Conn, identity ServerhostIdentity) (*FakeServerhost, error) {
	if nc == nil {
		return nil, errors.New("NATS connection is required")
	}
	if err := validateServerhostIdentity(identity); err != nil {
		return nil, err
	}

	lifecycleCtx, cancel := context.WithCancel(context.Background())
	fake := &FakeServerhost{
		nc:       nc,
		identity: identity,
		cancel:   cancel,
		scripts:  make(map[ServerhostCommandKind][]ServerhostBehavior),
		changed:  make(chan struct{}),
	}
	if err := fake.subscribe(lifecycleCtx); err != nil {
		cancel()
		return nil, err
	}
	return fake, nil
}

// Script appends responses for a command kind. Commands consume responses in
// recorded sequence order; success is the default after the script is exhausted.
func (f *FakeServerhost) Script(kind ServerhostCommandKind, behaviors ...ServerhostBehavior) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts[kind] = append(f.scripts[kind], behaviors...)
}

// Received returns defensive copies of commands of the requested kind.
func (f *FakeServerhost) Received(kind ServerhostCommandKind) []ServerhostCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneMatchingCommands(f.commands, kind)
}

// ReceivedAll returns defensive copies in deterministic receipt sequence.
func (f *FakeServerhost) ReceivedAll() []ServerhostCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneMatchingCommands(f.commands, 0)
}

// WaitFor waits until at least count commands of kind have been recorded.
func (f *FakeServerhost) WaitFor(
	ctx context.Context,
	kind ServerhostCommandKind,
	count int,
) ([]ServerhostCommand, error) {
	if count < 1 {
		return nil, fmt.Errorf("wait count must be positive: %d", count)
	}
	for {
		f.mu.Lock()
		commands := cloneMatchingCommands(f.commands, kind)
		changed := f.changed
		f.mu.Unlock()
		if len(commands) >= count {
			return commands, nil
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf(
				"wait for %d %s command(s): received %d; all receipts: %s: %w",
				count, kind, len(commands), f.receiptSummary(), ctx.Err(),
			)
		case <-changed:
		}
	}
}

// PublishStarting sends the actual serverhost-originated starting event.
func (f *FakeServerhost) PublishStarting(ctx context.Context, event *pb.InternalServerStartingEvent) error {
	return f.publishEvent(ctx, "starting", event)
}

// PublishStopped sends the actual serverhost-originated stopped event.
func (f *FakeServerhost) PublishStopped(ctx context.Context, event *pb.InternalServerStoppedEvent) error {
	return f.publishEvent(ctx, "stopped", event)
}

// PublishCleanupComplete sends the actual serverhost-originated cleanup event.
func (f *FakeServerhost) PublishCleanupComplete(
	ctx context.Context,
	event *pb.InternalServerCleanupCompleteEvent,
) error {
	return f.publishEvent(ctx, "cleanup-complete", event)
}

// SendStatus sends the actual request/reply server status message.
func (f *FakeServerhost) SendStatus(
	ctx context.Context,
	event *pb.ServerStatusEvent,
) (*pb.StatusAcknowledgment, error) {
	data, err := proto.Marshal(event)
	if err != nil {
		return nil, fmt.Errorf("marshal server status: %w", err)
	}
	msg, err := f.nc.RequestWithContext(ctx, f.serverSubject("status"), data)
	if err != nil {
		return nil, fmt.Errorf("request server status: %w", err)
	}
	var ack pb.StatusAcknowledgment
	if err := proto.Unmarshal(msg.Data, &ack); err != nil {
		return nil, fmt.Errorf("unmarshal status acknowledgment: %w", err)
	}
	return &ack, nil
}

// Close cancels blocked behaviors and drains every fake subscription.
func (f *FakeServerhost) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	f.cancel()
	subscriptions := append([]*natsgo.Subscription(nil), f.subscriptions...)
	f.mu.Unlock()

	var errs []error
	for _, subscription := range subscriptions {
		if err := subscription.Drain(); err != nil &&
			!errors.Is(err, natsgo.ErrBadSubscription) {
			errs = append(errs, err)
		}
	}
	if err := f.nc.Flush(); err != nil && !errors.Is(err, natsgo.ErrConnectionClosed) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// ServerhostSuccess responds with the protocol's successful acknowledgment.
func ServerhostSuccess() ServerhostBehavior {
	return func(context.Context, ServerhostCommand) ServerhostReply {
		return ServerhostReply{Mode: ServerhostReplySuccess}
	}
}

// ServerhostReject responds with an explicit protocol rejection.
func ServerhostReject(message string) ServerhostBehavior {
	return func(context.Context, ServerhostCommand) ServerhostReply {
		return ServerhostReply{Mode: ServerhostReplyRejected, ErrorMessage: message}
	}
}

// ServerhostExecutionFailure accepts a manual workflow but reports failure.
func ServerhostExecutionFailure(message string, durationMS int64) ServerhostBehavior {
	return func(context.Context, ServerhostCommand) ServerhostReply {
		return ServerhostReply{
			Mode:         ServerhostReplyExecutionFailure,
			ErrorMessage: message,
			DurationMS:   durationMS,
		}
	}
}

// ServerhostMalformedReply responds with bytes that cannot decode as protobuf.
func ServerhostMalformedReply() ServerhostBehavior {
	return func(context.Context, ServerhostCommand) ServerhostReply {
		return ServerhostReply{Mode: ServerhostReplyMalformed}
	}
}

// ServerhostNoReply records the command without replying.
func ServerhostNoReply() ServerhostBehavior {
	return func(context.Context, ServerhostCommand) ServerhostReply {
		return ServerhostReply{Mode: ServerhostReplyNone}
	}
}

// ServerhostAfter blocks on a caller-controlled gate or fake cleanup, without
// relying on sleeps.
func ServerhostAfter(gate <-chan struct{}, next ServerhostBehavior) ServerhostBehavior {
	return func(ctx context.Context, command ServerhostCommand) ServerhostReply {
		select {
		case <-ctx.Done():
			return ServerhostReply{Mode: ServerhostReplyNone}
		case <-gate:
			return next(ctx, command)
		}
	}
}

func (f *FakeServerhost) subscribe(ctx context.Context) error {
	subjects := []struct {
		subject string
		kind    ServerhostCommandKind
	}{
		{f.serverhostSubject("start"), ServerhostCommandStart},
		{f.serverSubject("stop"), ServerhostCommandStop},
		{f.serverhostSubject("workflow.manual"), ServerhostCommandManualWorkflow},
	}
	for _, entry := range subjects {
		kind := entry.kind
		subscription, err := f.nc.Subscribe(entry.subject, func(msg *natsgo.Msg) {
			f.handle(ctx, kind, msg)
		})
		if err != nil {
			_ = f.Close()
			return fmt.Errorf("subscribe %s: %w", entry.subject, err)
		}
		f.subscriptions = append(f.subscriptions, subscription)
	}
	if err := f.nc.Flush(); err != nil {
		_ = f.Close()
		return fmt.Errorf("flush fake serverhost subscriptions: %w", err)
	}
	return nil
}

func (f *FakeServerhost) handle(ctx context.Context, kind ServerhostCommandKind, msg *natsgo.Msg) {
	command := f.decode(kind, msg)

	f.mu.Lock()
	f.nextSequence++
	command.Sequence = f.nextSequence
	f.commands = append(f.commands, command)
	behavior := f.nextBehavior(kind)
	close(f.changed)
	f.changed = make(chan struct{})
	f.mu.Unlock()

	reply := behavior(ctx, cloneCommand(command))
	payload, send := f.replyPayload(command, reply)
	if send && msg.Reply != "" {
		_ = msg.Respond(payload)
	}
}

func (f *FakeServerhost) decode(kind ServerhostCommandKind, msg *natsgo.Msg) ServerhostCommand {
	command := ServerhostCommand{
		Kind:    kind,
		Subject: msg.Subject,
		Reply:   msg.Reply,
		Payload: append([]byte(nil), msg.Data...),
	}
	switch kind {
	case ServerhostCommandStart:
		command.Start = new(pb.StartServerRequest)
		command.DecodeError = proto.Unmarshal(msg.Data, command.Start)
	case ServerhostCommandStop:
		command.Stop = &ServerhostStopCommand{
			ServerID: f.identity.ServerID,
			Payload:  append([]byte(nil), msg.Data...),
		}
	case ServerhostCommandManualWorkflow:
		command.ManualWorkflow = new(pb.ExecuteManualWorkflowRequest)
		command.DecodeError = proto.Unmarshal(msg.Data, command.ManualWorkflow)
	}
	return command
}

func (f *FakeServerhost) nextBehavior(kind ServerhostCommandKind) ServerhostBehavior {
	script := f.scripts[kind]
	if len(script) == 0 {
		return ServerhostSuccess()
	}
	behavior := script[0]
	f.scripts[kind] = script[1:]
	return behavior
}

func (f *FakeServerhost) replyPayload(command ServerhostCommand, reply ServerhostReply) ([]byte, bool) {
	switch reply.Mode {
	case ServerhostReplyMalformed:
		return []byte{0xff}, true
	case ServerhostReplyNone:
		return nil, false
	}

	var message proto.Message
	switch command.Kind {
	case ServerhostCommandStart:
		message = startAcknowledgment(command, reply)
	case ServerhostCommandStop:
		message = stopAcknowledgment(f.identity.ServerID, reply)
	case ServerhostCommandManualWorkflow:
		message = workflowAcknowledgment(command, reply)
	}
	data, err := proto.Marshal(message)
	if err != nil {
		return []byte{0xff}, true
	}
	return data, true
}

func (f *FakeServerhost) publishEvent(ctx context.Context, action string, event proto.Message) error {
	data, err := proto.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal server %s event: %w", action, err)
	}
	if err := f.nc.Publish(f.serverSubject(action), data); err != nil {
		return fmt.Errorf("publish server %s event: %w", action, err)
	}
	if err := f.nc.FlushWithContext(ctx); err != nil {
		return fmt.Errorf("flush server %s event: %w", action, err)
	}
	return nil
}

func (f *FakeServerhost) serverhostSubject(action string) string {
	return fmt.Sprintf("%s.serverhost.%s.%s", f.identity.NetworkID, f.identity.ServerhostID, action)
}

func (f *FakeServerhost) serverSubject(action string) string {
	return fmt.Sprintf("%s.server.%s.%s", f.identity.NetworkID, f.identity.ServerID, action)
}

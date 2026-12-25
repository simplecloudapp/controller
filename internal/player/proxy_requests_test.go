package player

import (
	"context"
	"errors"
	"testing"

	playerv2 "buf.build/gen/go/simplecloud/player/protocolbuffers/go"
	natsgo "github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

type replyingRequester struct {
	reply proto.Message
	err   error

	subject     string
	request     playerv2.KickPlayerRequest
	hasDeadline bool
}

func (r *replyingRequester) RequestWithContext(ctx context.Context, subject string, data []byte) (*natsgo.Msg, error) {
	r.subject = subject
	_, r.hasDeadline = ctx.Deadline()
	err := proto.Unmarshal(data, &r.request)
	if err != nil {
		return nil, err
	}
	if r.err != nil {
		return nil, r.err
	}

	replyData, err := proto.Marshal(r.reply)
	if err != nil {
		return nil, err
	}
	return &natsgo.Msg{Data: replyData}, nil
}

func TestRequestFromProxyDecodesTheReply(t *testing.T) {
	t.Parallel()

	requester := &replyingRequester{reply: &playerv2.KickPlayerResponse{Success: true}}
	request := &playerv2.KickPlayerRequest{PlayerId: "player-id"}
	var response playerv2.KickPlayerResponse

	err := RequestFromProxy(t.Context(), requester, "network.player.player-id.kick", request, &response)
	if err != nil {
		t.Fatalf("RequestFromProxy() error = %v", err)
	}
	if !response.GetSuccess() {
		t.Fatal("response.Success = false, want true")
	}
	if requester.subject != "network.player.player-id.kick" {
		t.Fatalf("subject = %q, want network.player.player-id.kick", requester.subject)
	}
	if requester.request.GetPlayerId() != "player-id" {
		t.Fatalf("request player = %q, want player-id", requester.request.GetPlayerId())
	}
	if !requester.hasDeadline {
		t.Fatal("request has no deadline, want proxyRequestTimeout")
	}
}

func TestRequestFromProxyWrapsRequestErrors(t *testing.T) {
	t.Parallel()

	requester := &replyingRequester{err: natsgo.ErrNoResponders}
	var response playerv2.KickPlayerResponse

	err := RequestFromProxy(t.Context(), requester, "network.player.player-id.kick", &playerv2.KickPlayerRequest{}, &response)
	if !errors.Is(err, natsgo.ErrNoResponders) {
		t.Fatalf("err = %v, want %v", err, natsgo.ErrNoResponders)
	}
}

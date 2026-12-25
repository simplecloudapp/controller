//go:build integration

package testsupport

import (
	"fmt"
	"strings"

	pb "buf.build/gen/go/simplecloud/controller/protocolbuffers/go"
	"google.golang.org/protobuf/proto"
)

func (f *FakeServerhost) receiptSummary() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(f.commands))
	for _, command := range f.commands {
		parts = append(parts, fmt.Sprintf("#%d %s %s", command.Sequence, command.Kind, command.Subject))
	}
	return strings.Join(parts, "; ")
}

func validateServerhostIdentity(identity ServerhostIdentity) error {
	values := map[string]string{
		"network ID":    identity.NetworkID,
		"serverhost ID": identity.ServerhostID,
		"server ID":     identity.ServerID,
	}
	for name, value := range values {
		if value == "" || strings.ContainsAny(value, ".*> \t\r\n") {
			return fmt.Errorf("%s %q is not one NATS subject token", name, value)
		}
	}
	return nil
}

func cloneMatchingCommands(commands []ServerhostCommand, kind ServerhostCommandKind) []ServerhostCommand {
	cloned := make([]ServerhostCommand, 0, len(commands))
	for _, command := range commands {
		if kind == 0 || command.Kind == kind {
			cloned = append(cloned, cloneCommand(command))
		}
	}
	return cloned
}

func cloneCommand(command ServerhostCommand) ServerhostCommand {
	command.Payload = append([]byte(nil), command.Payload...)
	if command.Start != nil {
		command.Start = proto.Clone(command.Start).(*pb.StartServerRequest)
	}
	if command.Stop != nil {
		command.Stop = &ServerhostStopCommand{
			ServerID: command.Stop.ServerID,
			Payload:  append([]byte(nil), command.Stop.Payload...),
		}
	}
	if command.ManualWorkflow != nil {
		command.ManualWorkflow = proto.Clone(command.ManualWorkflow).(*pb.ExecuteManualWorkflowRequest)
	}
	return command
}

func startAcknowledgment(command ServerhostCommand, reply ServerhostReply) *pb.StartServerAcknowledgment {
	return &pb.StartServerAcknowledgment{
		ServerId:     command.Start.GetServerId(),
		Accepted:     reply.Mode == ServerhostReplySuccess,
		ErrorMessage: reply.ErrorMessage,
	}
}

func stopAcknowledgment(serverID string, reply ServerhostReply) *pb.StopServerAcknowledgment {
	return &pb.StopServerAcknowledgment{
		ServerId:     serverID,
		Accepted:     reply.Mode == ServerhostReplySuccess,
		ErrorMessage: reply.ErrorMessage,
	}
}

func workflowAcknowledgment(
	command ServerhostCommand,
	reply ServerhostReply,
) *pb.ExecuteManualWorkflowAcknowledgment {
	request := command.ManualWorkflow
	return &pb.ExecuteManualWorkflowAcknowledgment{
		ServerId:     request.GetServerId(),
		WorkflowId:   request.GetWorkflowId(),
		Accepted:     reply.Mode != ServerhostReplyRejected,
		Success:      reply.Mode == ServerhostReplySuccess,
		ErrorMessage: reply.ErrorMessage,
		DurationMs:   reply.DurationMS,
	}
}

func (k ServerhostCommandKind) String() string {
	switch k {
	case ServerhostCommandStart:
		return "start"
	case ServerhostCommandStop:
		return "stop"
	case ServerhostCommandManualWorkflow:
		return "manual-workflow"
	default:
		return fmt.Sprintf("unknown(%d)", k)
	}
}

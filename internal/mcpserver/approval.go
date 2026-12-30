package mcpserver

import (
	"context"
	"os"
	"path/filepath"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"getspin/internal/domain"
	"getspin/internal/present"
)

// The names of the only field in each question.
const (
	fieldApprove = "approve"
	fieldProject = "project"
)

// withApproval runs a tool. When it needs approval, the result asks the client to show
// the request to the developer. The client then repeats the call with the answer, which
// is not among the arguments that the agent writes.
func withApproval[Out any](ctx context.Context, s *server, req *mcp.CallToolRequest, run func(context.Context) (Out, error)) (*mcp.CallToolResult, Out, error) {
	var none Out
	for id, response := range req.Params.InputResponses {
		answer, ok := response.(*mcp.ElicitResult)
		if !ok {
			continue
		}
		if out, err, answered := answeredElsewhere[Out](ctx, s, domain.RequestID(id)); answered {
			if err != nil {
				return nil, none, visible(err)
			}
			return nil, out, nil
		}
		if err := s.record(ctx, domain.RequestID(id), answer); err != nil {
			return nil, none, visible(err)
		}
	}
	out, err := run(ctx)
	request, pending := domain.PendingApproval(err)
	if !pending {
		if err != nil {
			return nil, none, visible(err)
		}
		return nil, out, nil
	}
	if !canAsk(req) {
		return nil, none, visible(err) // It names the command to approve with.
	}
	ask, err := s.question(ctx, request)
	if err != nil {
		return nil, none, visible(err)
	}
	askElsewhere(ctx, s, request, run)
	return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{string(request.RequestID): ask}}, none, nil
}

func canAsk(req *mcp.CallToolRequest) bool {
	client := req.ClientCapabilities()
	return client != nil && client.Elicitation != nil && (client.Elicitation.Form != nil || client.Elicitation.URL == nil)
}

// question describes the request to the developer. It asks for an explicit yes, so that a
// form that is submitted without reading it approves nothing.
//
// Claude Code shows only the first three lines of the message, and one line below the
// field. So the message starts with a summary, and the field says where all of it is.
func (s *server) question(ctx context.Context, request domain.ApprovalRequest) (*mcp.ElicitParams, error) {
	full, err := present.Request(ctx, s.Engine, s.Root, request)
	if err != nil {
		return nil, err
	}
	summary, err := present.Summary(ctx, s.Engine, s.Root, request)
	if err != nil {
		return nil, err
	}
	if s.Simulated {
		summary, full = "SIMULATION, nothing real happens. "+summary, "SIMULATION: nothing real will happen.\n\n"+full
	}
	details := "Yes, do exactly what is described above."
	if s.details != "" {
		file := filepath.Join(s.details, string(request.RequestID)[max(0, len(request.RequestID)-8):]+".txt")
		if err := os.WriteFile(file, []byte(full+"\n"), 0o600); err != nil {
			return nil, err
		}
		details = "Full details: " + file
	}
	name, field := fieldApprove, &jsonschema.Schema{Type: "boolean", Title: "Approve", Description: details}
	if destroy, ok := request.Subject.(domain.DestroySubject); ok {
		name, field = fieldProject, &jsonschema.Schema{Type: "string", Title: "Type " + destroy.Project + " to delete it", Description: details}
	}
	return &mcp.ElicitParams{Mode: "form", Message: summary + "\n\n" + full, RequestedSchema: &jsonschema.Schema{
		Type: "object", Properties: map[string]*jsonschema.Schema{name: field}, Required: []string{name},
	}}, nil
}

// record saves the developer's answer, or returns an error if it is not a yes.
func (s *server) record(ctx context.Context, id domain.RequestID, answer *mcp.ElicitResult) error {
	request, err := s.Approvals.Request(ctx, s.Root, id)
	if err != nil {
		return err
	}
	agreed := answer.Action == "accept"
	if destroy, ok := request.Subject.(domain.DestroySubject); ok {
		agreed = agreed && answer.Content[fieldProject] == any(destroy.Project)
	} else {
		agreed = agreed && answer.Content[fieldApprove] == any(true)
	}
	if !agreed {
		return declined()
	}
	_, err = s.Approvals.Approve(ctx, s.Root, id, domain.ApprovedInClient)
	return err
}

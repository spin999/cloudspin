package mcpserver

import (
	"encoding/json/v2"
	"os"
	"path/filepath"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"getspin/internal/domain"
)

// Claude Code starts one server for each project. Other AI tools start a plugin's server
// without saying which project is open, so there every call has to name it.

const fieldProjectDir = "projectDir"

const anyProject = `
- Every tool needs projectDir: the absolute path of the project folder that the developer has open. Never use another project unless they ask for it.`

// call is one use of a tool.
type call struct {
	req  *mcp.CallToolRequest
	root string
	// key is the same when a client or an agent repeats the call.
	key string
}

func (s *server) newCall(req *mcp.CallToolRequest, in any) (call, error) {
	root := s.Root
	if root == "" {
		var err error
		if root, err = s.projectOf(req); err != nil {
			return call{}, err
		}
	}
	key, err := json.Marshal([]any{req.Params.Name, root, in}, json.Deterministic(true))
	return call{req: req, root: root, key: string(key)}, err
}

func (s *server) projectOf(req *mcp.CallToolRequest) (string, error) {
	var in struct {
		Dir string `json:"projectDir"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
		return "", err
	}
	if info, err := os.Stat(in.Dir); !filepath.IsAbs(in.Dir) || err != nil || !info.IsDir() {
		return "", domain.Errorf(domain.CodeInvalidInput, "projectDir must be the absolute path of the project folder.")
	}
	return s.FindRoot(filepath.Clean(in.Dir)), nil
}

// withProjectDir returns the schema of In with the project folder added.
func withProjectDir[In any]() *jsonschema.Schema {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic("mcpserver: " + err.Error()) // The input types are fixed.
	}
	if schema.Properties == nil {
		schema.Properties = map[string]*jsonschema.Schema{}
	}
	schema.Properties[fieldProjectDir] = &jsonschema.Schema{Type: "string", Description: "absolute path of the project folder that the developer has open"}
	schema.Required = append(schema.Required, fieldProjectDir)
	return schema
}

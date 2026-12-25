package engine_test

import (
	"reflect"
	"regexp"
	"testing"

	"getspin/internal/engine"
)

func TestOperationsDescribeEveryEngineMethod(t *testing.T) {
	methods := reflect.TypeFor[engine.Engine]()
	described, tools := map[string]bool{}, map[string]bool{}
	for _, op := range engine.Operations() {
		if _, ok := methods.MethodByName(op.Method); !ok || described[op.Method] {
			t.Errorf("%s is unknown or repeated", op.Method)
		}
		described[op.Method] = true
		if op.Tool != "" && tools[op.Tool] {
			t.Errorf("tool %s is repeated", op.Tool)
		}
		tools[op.Tool] = true
	}
	for method := range methods.Methods() {
		if !described[method.Name] {
			t.Errorf("%s is missing from Operations", method.Name)
		}
	}
}

// An agent must have no way to approve something, and no access to state backups.
func TestAgentsCannotApprove(t *testing.T) {
	approval := regexp.MustCompile(`(?i)approv|passphrase|state`)
	for _, op := range engine.Operations() {
		if approval.MatchString(op.Tool) {
			t.Errorf("tool %s must not exist", op.Tool)
		}
	}
	for _, input := range []reflect.Type{
		reflect.TypeFor[engine.SourceInput](), reflect.TypeFor[engine.OpenPullRequestInput](), reflect.TypeFor[engine.MergePullRequestInput](),
		reflect.TypeFor[engine.CreatePlanInput](), reflect.TypeFor[engine.LogsInput](),
	} {
		for field := range input.Fields() {
			if approval.MatchString(field.Name) {
				t.Errorf("%s.%s must not exist", input.Name(), field.Name)
			}
		}
	}
}

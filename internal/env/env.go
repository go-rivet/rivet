package env

import (
	"fmt"
	"os"

	"github.com/go-rivet/rivet/pkg/rivet/taskfile/ast"
)

const taskVarPrefix = "TASK_"

func GetFromVars(vars *ast.Vars) []string {
	environ := make([]string, 0, vars.Len())

	for k, v := range vars.All() {
		actualVal := v.Value
		if v.Live != nil {
			actualVal = v.Live
		}
		if !isTypeAllowed(actualVal) {
			continue
		}
		var strVal string
		if s, ok := actualVal.(string); ok {
			strVal = s
		} else {
			strVal = fmt.Sprint(actualVal)
		}
		environ = append(environ, k+"="+strVal)
	}

	return environ
}

func isTypeAllowed(v any) bool {
	switch v.(type) {
	case string, bool, int, float32, float64:
		return true
	default:
		return false
	}
}

func GetTaskEnv(key string) string {
	return os.Getenv(taskVarPrefix + key)
}

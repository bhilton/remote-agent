package acceptance

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// agentModules lists the modules, besides this one and the standard library,
// that may be linked into the agent. It is empty on purpose: the project
// takes a dependency only with a stated reason (ADR 0011), and adding a line
// here is where that reason gets reviewed.
var agentModules = map[string]bool{}

// The library that checks responses against the API description is for the
// suite only (ADR 0022). It is in go.mod, so nothing but this test stops it,
// or anything it brings along, from reaching the agent or the client.
func TestAgentLinksNoUnexpectedModules(t *testing.T) {
	covers(t, "ADR 0011", "ADR 0021", "ADR 0022")
	t.Parallel()
	// Build tags select different files, and so different imports, for each
	// operating system.
	for _, goos := range []string{"linux", "windows", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			list := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{.Path}}{{end}}",
				agentPackage, modulePath+"/client")
			list.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
			list.Stderr = os.Stderr
			output, err := list.Output()
			if err != nil {
				t.Fatalf("go list: %v", err)
			}
			modules := strings.Fields(string(output))
			if len(modules) == 0 {
				t.Fatal("go list named no module; the check is not looking at anything")
			}
			for _, module := range modules {
				if module != modulePath && !agentModules[module] {
					t.Errorf("the agent or the client links %s, which is not an agreed dependency", module)
				}
			}
		})
	}
}

package create_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cirruslabs/orchard/internal/command/create"
	"github.com/cirruslabs/orchard/internal/config"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/stretchr/testify/require"
)

func TestCreateVMCPUAndMemory(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		wantCPU    uint64
		wantMemory uint64
	}{
		{
			// Leave the values unset so that the worker's defaults apply
			name: "implicit",
		},
		{
			name:       "explicit",
			args:       []string{"--cpu", "2", "--memory", "4096"},
			wantCPU:    2,
			wantMemory: 4096,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var created *v1.VM

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/vms" {
					w.WriteHeader(http.StatusNotFound)

					return
				}

				var vm v1.VM
				if err := json.NewDecoder(r.Body).Decode(&vm); err != nil {
					w.WriteHeader(http.StatusBadRequest)

					return
				}
				created = &vm

				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(server.Close)

			t.Setenv("ORCHARD_HOME", t.TempDir())
			t.Setenv(config.OrchardURL, server.URL)

			command := create.NewCommand()
			command.SetArgs(append([]string{"vm", "test-vm"}, tc.args...))
			require.NoError(t, command.ExecuteContext(t.Context()))

			require.NotNil(t, created)
			require.Equal(t, tc.wantCPU, created.CPU)
			require.Equal(t, tc.wantMemory, created.Memory)
		})
	}
}

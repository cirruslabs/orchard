package get_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cirruslabs/orchard/internal/command/get"
	"github.com/stretchr/testify/require"
)

func TestGetWorkerUsage(t *testing.T) {
	const name = "alder"
	const flag = "--show-usage"
	const worker = `{"name":"alder","resources":{
		"build-licenses":2,"org.cirruslabs.logical-cores":12,"org.cirruslabs.memory-mib":32768,"org.cirruslabs.tart-vms":2
	}}`
	const vms = `[
		{"worker":"alder","status":"running",
		 "resources":{"build-licenses":1,"org.cirruslabs.memory-mib":24576,"org.cirruslabs.tart-vms":1}},
		{"worker":"alder","status":"failed","conditions":[{"type":"scheduled","state":"true"}],
		 "resources":{"build-licenses":2,"retired-license":1}},
		{"worker":"alder","conditions":[{"type":"scheduled","state":"false"}],
		 "resources":{"org.cirruslabs.memory-mib":16384}},
		{"worker":"alder","status":"running","resources":{}},
		{"worker":"birch","status":"running","resources":{"org.cirruslabs.tart-vms":1}}
	]`
	for _, tc := range []struct {
		name        string
		args        []string
		wantVMReads int
		listFails   bool
	}{
		{name: "default", args: []string{name}},
		{name: "field", args: []string{"alder/name", flag}},
		{name: "reservations", args: []string{flag, name}, wantVMReads: 1},
		{name: "list error", args: []string{name, flag}, wantVMReads: 1, listFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var workerReads, vmReads int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
				}
				switch r.URL.Path {
				case "/v1/workers/alder":
					workerReads++
					fmt.Fprint(w, worker)
				case "/v1/vms":
					vmReads++
					if r.URL.Query().Get("filter") != "worker=alder" {
						t.Errorf("unexpected VM filter %q", r.URL.RawQuery)
					}
					if tc.listFails {
						http.Error(w, "VM listing unavailable", http.StatusServiceUnavailable)
						return
					}
					fmt.Fprint(w, vms)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Setenv("ORCHARD_HOME", t.TempDir())
			t.Setenv("ORCHARD_URL", server.URL)
			t.Setenv("ORCHARD_SERVICE_ACCOUNT_NAME", "")
			t.Setenv("ORCHARD_SERVICE_ACCOUNT_TOKEN", "")
			cmd := get.NewCommand()
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			var output bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetArgs(append([]string{"worker"}, tc.args...))
			err := cmd.Execute()
			server.Close()
			require.Equal(t, 1, workerReads)
			require.Equal(t, tc.wantVMReads, vmReads)
			if tc.listFails {
				require.Error(t, err)
				require.Empty(t, output.String())
				return
			}
			require.NoError(t, err)
			switch tc.name {
			case "default":
				require.Contains(t, output.String(), "org.cirruslabs.memory-mib: 32768")
				require.NotContains(t, output.String(), "Reserved")
			case "field":
				require.Equal(t, "alder\n", output.String())
			case "reservations":
				_, usage, ok := strings.Cut(output.String(), "\n\n")
				require.True(t, ok)
				require.Equal(t, strings.Fields(`Resource Advertised Reserved Available
					build-licenses 2 3 0
					org.cirruslabs.logical-cores 12 0 12
					org.cirruslabs.memory-mib 32768 24576 8192
					org.cirruslabs.tart-vms 2 1 1
					retired-license 0 1 0`), strings.Fields(usage))
			}
		})
	}
}

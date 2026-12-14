package proxmoxvm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadProxmoxNodesIncludesOfflineNodesWithoutInspectingGuests(t *testing.T) {
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api2/json/nodes" {
			t.Errorf("unexpected guest lookup: %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("Authorization") != "PVEAPIToken=user@pve!nodes=secret" {
			t.Error("missing authentication")
		}
		fmt.Fprint(w, `{"data":[{"node":"pve-2","status":"offline"},{"node":"pve","status":"online","maxcpu":16,"maxmem":68719476736,"mem":25769803776}]}`)
	}))
	defer server.Close()
	nodes, err := ReadProxmoxNodes(context.Background(), server.URL, false, "user@pve!nodes", "secret")
	if err != nil || len(nodes) != 2 || nodes[0].Name != "pve" || !nodes[0].Online || nodes[0].Cores != 16 || nodes[0].MemoryMiB != 65536 || nodes[0].FreeMemoryMiB != 40960 || nodes[1].Online || calls != 1 {
		t.Fatalf("unexpected nodes: %#v %v", nodes, err)
	}
}

func TestReadProxmoxNodesDoesNotExposeRemoteCredentials(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		fmt.Fprint(w, "private Proxmox error token=secret")
	}))
	defer server.Close()
	_, err := ReadProxmoxNodes(context.Background(), server.URL, false, "user@pve!nodes", "secret")
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("remote error was not sanitized")
	}
}

func TestAVMMayNotHaveMoreCoresThanItsProxmoxServer(t *testing.T) {
	nodes := []nodeResource{{Node: "pve", Status: "online", MaxCPU: 16}, {Node: "pve-2", Status: "online"}}
	if issue := coresIssue(nodes, "pve", 16); issue != "" {
		t.Fatalf("all the cores of the server: %s", issue)
	}
	if issue := coresIssue(nodes, "pve", 24); issue != "Proxmox server pve has 16 CPU cores; the VM asks for 24." {
		t.Fatalf("more cores than the server: %q", issue)
	}
	if issue := coresIssue(nodes, "pve-2", 64); issue != "" {
		t.Fatalf("a server that does not report its cores: %s", issue)
	}
}

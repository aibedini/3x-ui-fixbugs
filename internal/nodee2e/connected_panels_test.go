package nodee2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"
)

// spoke is a panel that has the shared server as an ordinary node.
type spoke struct {
	*panel
	localID, nodeID, panelID int
}

type spokeNodeView struct {
	Id          int    `json:"id"`
	Status      string `json:"status"`
	PanelCut    bool   `json:"panelCut"`
	ConfigDirty bool   `json:"configDirty"`
}

type refusalView struct {
	Email      string `json:"email"`
	Reason     string `json:"reason"`
	Suggestion string `json:"suggestion"`
}

type connectedPanelView struct {
	Id            int    `json:"id"`
	Name          string `json:"name"`
	State         string `json:"state"`
	ClientCount   int    `json:"clientCount"`
	ConflictCount int    `json:"conflictCount"`
}

func decodeObj[T any](p *panel, raw json.RawMessage) T {
	p.t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		p.t.Fatalf("%s: decode %s: %v", p.name, raw, err)
	}
	return out
}

func sortedEmails(p *panel, inboundID int) []string {
	p.t.Helper()
	for _, inbound := range p.inbounds() {
		if inbound.Id == inboundID {
			emails := inbound.emails()
			slices.Sort(emails)
			return emails
		}
	}
	return nil
}

// onNode lists the clients this panel shows on the node's inbound.
func (s *spoke) onNode() []string {
	s.t.Helper()
	for _, inbound := range s.inbounds() {
		if inbound.NodeID != nil && *inbound.NodeID == s.nodeID {
			emails := inbound.emails()
			slices.Sort(emails)
			return emails
		}
	}
	return nil
}

func (s *spoke) node() spokeNodeView {
	s.t.Helper()
	for _, node := range decodeObj[[]spokeNodeView](s.panel, s.call(http.MethodGet, "/panel/api/nodes/list", nil)) {
		if node.Id == s.nodeID {
			return node
		}
	}
	s.t.Fatalf("%s: node %d is gone", s.name, s.nodeID)
	return spokeNodeView{}
}

func (s *spoke) refusals() []refusalView {
	s.t.Helper()
	return decodeObj[[]refusalView](s.panel, s.call(http.MethodGet, "/panel/api/nodes/refusals", nil))
}

// Two panels add one server as their node with the same token; its admin can cut either off.
func TestConnectedPanelsKeepEachPanelsClientsApart(t *testing.T) {
	bin := panelBinary(t)
	shared := newPanel(t, bin, "shared")
	first := &spoke{panel: newPanel(t, bin, "panel-first")}
	second := &spoke{panel: newPanel(t, bin, "panel-second")}
	for _, p := range []*panel{shared, first.panel, second.panel} {
		p.start()
	}
	sharedInbound := decodeObj[inboundView](shared, shared.call(http.MethodPost, "/panel/api/inbounds/add",
		vlessInbound("shared-in", freePort(t), nil, vlessClient("local"))))
	token := shared.mintToken("panels", "node-sync")

	// Both panels have a "dup", with different credentials.
	for i, s := range []*spoke{first, second} {
		name := []string{"first", "second"}[i]
		dup := vlessClient("dup")
		dup["id"] = newUUID(name + "-dup")
		s.localID = decodeObj[inboundView](s.panel, s.call(http.MethodPost, "/panel/api/inbounds/add",
			vlessInbound("own", freePort(t), nil, vlessClient(name+"-a"), dup))).Id
	}

	sharedHas := func(what string, want ...string) {
		t.Helper()
		slices.Sort(want)
		eventually(t, 90*time.Second, "the shared server "+what, func() (bool, string) {
			got := sortedEmails(shared, sharedInbound.Id)
			return slices.Equal(got, want), fmt.Sprint(got)
		})
	}
	lists := func(s *spoke, want ...string) {
		t.Helper()
		slices.Sort(want)
		eventually(t, 90*time.Second, s.name+" shows "+fmt.Sprint(want)+" on the node", func() (bool, string) {
			got := s.onNode()
			return slices.Equal(got, want), fmt.Sprint(got)
		})
	}
	connectedPanels := func() []connectedPanelView {
		t.Helper()
		return decodeObj[[]connectedPanelView](shared, shared.call(http.MethodGet, "/panel/api/nodes/panels", nil))
	}
	connect := func(s *spoke, label string) {
		t.Helper()
		known := map[int]bool{}
		for _, row := range connectedPanels() {
			known[row.Id] = true
		}
		s.nodeID = decodeObj[spokeNodeView](s.panel, s.call(http.MethodPost, "/panel/api/nodes/add", map[string]any{
			"name": "shared", "scheme": "http", "address": "127.0.0.1", "port": shared.port, "basePath": "/",
			"apiToken": token, "enable": true, "allowPrivateAddress": true, "attachAllClients": true,
		})).Id
		eventually(t, 60*time.Second, "the shared server lists "+s.name, func() (bool, string) {
			rows := connectedPanels()
			for _, row := range rows {
				if !known[row.Id] {
					s.panelID = row.Id
					return true, ""
				}
			}
			return false, fmt.Sprintf("%+v", rows)
		})
		shared.call(http.MethodPost, "/panel/api/nodes/panels/rename/"+strconv.Itoa(s.panelID), map[string]any{"name": label})
	}
	setEnable := func(s *spoke, enable bool) int {
		t.Helper()
		return decodeObj[struct {
			Removed int `json:"removed"`
		}](shared, shared.call(http.MethodPost, "/panel/api/nodes/panels/setEnable/"+strconv.Itoa(s.panelID),
			map[string]any{"enable": enable})).Removed
	}

	connect(first, "z1")
	sharedHas("takes the first panel's clients", "local", "first-a", "dup")
	lists(first, "local", "first-a", "dup")

	connect(second, "z2")
	sharedHas("takes what it can of the second panel", "local", "first-a", "dup", "second-a")
	lists(second, "local", "second-a")

	want := refusalView{Email: "dup", Reason: "name_used_by_panel", Suggestion: "dup-z2"}
	refused := func() (bool, string) {
		rows := second.refusals()
		return len(rows) == 1 && rows[0] == want, fmt.Sprint(rows)
	}
	eventually(t, 60*time.Second, "the second panel is told about the taken name", refused)
	conflicts := func() []refusalView {
		t.Helper()
		return decodeObj[[]refusalView](shared, shared.call(http.MethodGet, "/panel/api/nodes/panels/conflicts/"+strconv.Itoa(second.panelID), nil))
	}
	if got := conflicts(); len(got) != 1 || got[0].Email != "dup" {
		t.Fatalf("conflicts on the shared server = %+v", got)
	}

	// Two sync rounds later the refusal stands and nothing keeps pushing.
	time.Sleep(12 * time.Second)
	if ok, detail := refused(); !ok {
		t.Fatalf("refusal did not hold: %s", detail)
	}
	if node := second.node(); node.ConfigDirty || node.Status != "online" {
		t.Fatalf("refused client keeps the node busy: %+v", node)
	}

	first.call(http.MethodPost, "/panel/api/clients/add", map[string]any{
		"client": vlessClient("first-later"), "inboundIds": []int{first.localID},
	})
	sharedHas("takes a client added later", "local", "first-a", "dup", "first-later", "second-a")

	second.call(http.MethodPost, "/panel/api/nodes/refusals/rename", map[string]any{
		"nodeId": second.nodeID, "items": []map[string]any{{"email": "dup", "newEmail": "dup-z2"}},
	})
	sharedHas("takes the renamed client", "local", "first-a", "dup", "first-later", "second-a", "dup-z2")
	lists(second, "local", "second-a", "dup-z2")
	eventually(t, 60*time.Second, "the refusal is gone on both sides", func() (bool, string) {
		rows, theirs := second.refusals(), conflicts()
		return len(rows) == 0 && len(theirs) == 0, fmt.Sprint(rows, theirs)
	})

	if removed := setEnable(first, false); removed != 3 {
		t.Fatalf("switching the first panel off removed %d clients, want 3", removed)
	}
	sharedHas("drops only the first panel's clients", "local", "second-a", "dup-z2")
	eventually(t, 60*time.Second, "the first panel learns it was cut off", func() (bool, string) {
		node := first.node()
		return node.PanelCut, fmt.Sprintf("%+v", node)
	})
	time.Sleep(12 * time.Second)
	sharedHas("still holds only the second panel's clients", "local", "second-a", "dup-z2")
	if got := sortedEmails(first.panel, first.localID); !slices.Equal(got, []string{"dup", "first-a", "first-later"}) {
		t.Fatalf("the cut panel lost its own clients: %v", got)
	}

	setEnable(first, true)
	sharedHas("takes the first panel back", "local", "first-a", "dup", "first-later", "second-a", "dup-z2")
	lists(first, "local", "first-a", "dup", "first-later")
}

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

// spoke is a panel connected to the hub with a connection code.
type spoke struct {
	*panel
	localID, nodeID, linkID int
}

type hubNodeView struct {
	Id          int    `json:"id"`
	Enable      bool   `json:"enable"`
	Status      string `json:"status"`
	HubCut      bool   `json:"hubCut"`
	ConfigDirty bool   `json:"configDirty"`
}

type hubRefusalView struct {
	Email      string `json:"email"`
	Reason     string `json:"reason"`
	Suggestion string `json:"suggestion"`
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

func (s *spoke) hubInbound() (inboundView, bool) {
	s.t.Helper()
	for _, inbound := range s.inbounds() {
		if inbound.NodeID != nil && *inbound.NodeID == s.nodeID {
			return inbound, true
		}
	}
	return inboundView{}, false
}

// onHub lists the clients this panel shows on the hub's inbound.
func (s *spoke) onHub() []string {
	s.t.Helper()
	inbound, _ := s.hubInbound()
	emails := inbound.emails()
	slices.Sort(emails)
	return emails
}

func (s *spoke) node() hubNodeView {
	s.t.Helper()
	for _, node := range decodeObj[[]hubNodeView](s.panel, s.call(http.MethodGet, "/panel/api/nodes/list", nil)) {
		if node.Id == s.nodeID {
			return node
		}
	}
	s.t.Fatalf("%s: hub node %d is gone", s.name, s.nodeID)
	return hubNodeView{}
}

func (s *spoke) refusals() []hubRefusalView {
	s.t.Helper()
	return decodeObj[[]hubRefusalView](s.panel, s.call(http.MethodGet, "/panel/api/nodes/hub/refusals", nil))
}

// A hub serves the clients of two panels, and either side can cut one panel off.
func TestHubLinksKeepEachPanelsClientsApart(t *testing.T) {
	bin := panelBinary(t)
	hub := newPanel(t, bin, "hub")
	first := &spoke{panel: newPanel(t, bin, "spoke-first")}
	second := &spoke{panel: newPanel(t, bin, "spoke-second")}
	for _, p := range []*panel{hub, first.panel, second.panel} {
		p.start()
	}
	hubInbound := decodeObj[inboundView](hub, hub.call(http.MethodPost, "/panel/api/inbounds/add",
		vlessInbound("hub-in", freePort(t), nil, vlessClient("hub-local"))))

	// Both panels have a "dup", with different credentials.
	for i, s := range []*spoke{first, second} {
		name := []string{"first", "second"}[i]
		dup := vlessClient("dup")
		dup["id"] = newUUID(name + "-dup")
		s.localID = decodeObj[inboundView](s.panel, s.call(http.MethodPost, "/panel/api/inbounds/add",
			vlessInbound("own", freePort(t), nil, vlessClient(name+"-a"), dup))).Id
	}

	onHubPanel := func(what string, want ...string) {
		t.Helper()
		slices.Sort(want)
		eventually(t, 90*time.Second, "the hub "+what, func() (bool, string) {
			got := sortedEmails(hub, hubInbound.Id)
			return slices.Equal(got, want), fmt.Sprint(got)
		})
	}
	connect := func(s *spoke, name string) {
		t.Helper()
		code := decodeObj[struct {
			Id   int    `json:"id"`
			Code string `json:"code"`
		}](hub, hub.call(http.MethodPost, "/panel/api/hub/links/add", map[string]any{"name": name, "url": hub.url()}))
		s.linkID = code.Id
		s.nodeID = decodeObj[hubNodeView](s.panel, s.call(http.MethodPost, "/panel/api/nodes/hub/connect", map[string]any{
			"code": code.Code, "name": "hub", "allowPrivateAddress": true, "attachAllClients": true,
		})).Id
	}
	lists := func(s *spoke, want ...string) {
		t.Helper()
		slices.Sort(want)
		eventually(t, 90*time.Second, s.name+" shows "+fmt.Sprint(want)+" on the hub", func() (bool, string) {
			got := s.onHub()
			return slices.Equal(got, want), fmt.Sprint(got)
		})
	}

	connect(first, "z1")
	onHubPanel("takes the first panel's clients", "hub-local", "first-a", "dup")
	lists(first, "first-a", "dup")

	connect(second, "z2")
	onHubPanel("takes what it can of the second panel", "hub-local", "first-a", "dup", "second-a")
	lists(second, "second-a")

	refused := func() (bool, string) {
		rows := second.refusals()
		return len(rows) == 1 && rows[0] == hubRefusalView{Email: "dup", Reason: "name_used_by_panel", Suggestion: "dup-z2"}, fmt.Sprint(rows)
	}
	eventually(t, 60*time.Second, "the second panel is told about the taken name", refused)
	conflicts := func() string {
		return string(hub.call(http.MethodGet, "/panel/api/hub/links/"+strconv.Itoa(second.linkID)+"/conflicts", nil))
	}
	if got := decodeObj[[]hubRefusalView](hub, json.RawMessage(conflicts())); len(got) != 1 || got[0].Email != "dup" {
		t.Fatalf("hub conflicts = %+v", got)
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
	onHubPanel("takes a client added later", "hub-local", "first-a", "dup", "first-later", "second-a")

	second.call(http.MethodPost, "/panel/api/nodes/hub/rename", map[string]any{
		"nodeId": second.nodeID, "items": []map[string]any{{"email": "dup", "newEmail": "dup-z2"}},
	})
	onHubPanel("takes the renamed client", "hub-local", "first-a", "dup", "first-later", "second-a", "dup-z2")
	lists(second, "second-a", "dup-z2")
	eventually(t, 60*time.Second, "the refusal is gone on both sides", func() (bool, string) {
		rows, hubRows := second.refusals(), conflicts()
		return len(rows) == 0 && hubRows == "[]", fmt.Sprint(rows, hubRows)
	})

	disconnected := decodeObj[struct {
		Removed int `json:"removed"`
	}](hub, hub.call(http.MethodPost, "/panel/api/hub/links/disconnect/"+strconv.Itoa(first.linkID), nil))
	if disconnected.Removed != 3 {
		t.Fatalf("disconnect removed %d clients, want 3", disconnected.Removed)
	}
	onHubPanel("drops only the first panel's clients", "hub-local", "second-a", "dup-z2")
	eventually(t, 60*time.Second, "the first panel learns it was cut off", func() (bool, string) {
		node := first.node()
		return node.HubCut, fmt.Sprintf("%+v", node)
	})
	time.Sleep(12 * time.Second)
	onHubPanel("still holds the second panel's clients", "hub-local", "second-a", "dup-z2")
	if got := sortedEmails(first.panel, first.localID); !slices.Equal(got, []string{"dup", "first-a", "first-later"}) {
		t.Fatalf("the cut panel lost its own clients: %v", got)
	}
	lists(first, "dup", "first-a", "first-later")

	hub.call(http.MethodPost, "/panel/api/hub/links/connect/"+strconv.Itoa(first.linkID), nil)
	onHubPanel("takes the first panel back", "hub-local", "first-a", "dup", "first-later", "second-a", "dup-z2")

	second.call(http.MethodPost, "/panel/api/nodes/setEnable/"+strconv.Itoa(second.nodeID), map[string]any{"enable": false})
	onHubPanel("drops a panel that left", "hub-local", "first-a", "dup", "first-later")
	second.call(http.MethodPost, "/panel/api/nodes/setEnable/"+strconv.Itoa(second.nodeID), map[string]any{"enable": true})
	onHubPanel("takes a panel that rejoined", "hub-local", "first-a", "dup", "first-later", "second-a", "dup-z2")
}

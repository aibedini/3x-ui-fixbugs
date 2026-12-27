package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

const (
	uuidLocal = "11111111-1111-4111-8111-111111111111"
	uuidA     = "22222222-2222-4222-8222-222222222222"
	uuidB     = "33333333-3333-4333-8333-333333333333"
	uuidBob   = "44444444-4444-4444-8444-444444444444"
)

// panelFixture is one node with its own client "local" and a token its panels share.
type panelFixture struct {
	node    *nodeUnderContract
	panels  service.NodePanelService
	token   string
	inbound *model.Inbound
}

type testPanel struct {
	f    *panelFixture
	guid string
}

func panelClient(email, uuid string) string {
	return `{"id":"` + uuid + `","email":"` + email + `","enable":true,"subId":"sub-` + email + `"}`
}

func newPanelFixture(t *testing.T) *panelFixture {
	t.Helper()
	f := &panelFixture{node: startContractNode(t)}
	created, _, err := (&service.InboundService{}).AddInbound(&model.Inbound{
		UserId: 1, Remark: "shared", Enable: true, Port: 24001, Protocol: model.VLESS, Tag: "node-in",
		Settings:       `{"decryption":"none","clients":[` + panelClient("local", uuidLocal) + `]}`,
		StreamSettings: `{"network":"tcp","security":"none"}`, Sniffing: `{}`,
	})
	if err != nil {
		t.Fatalf("add node inbound: %v", err)
	}
	f.inbound = created
	token, err := (&panel.ApiTokenService{}).Create("panels", model.ApiScopeNodeSync, 0)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	f.token = token.Token
	return f
}

func (f *panelFixture) panel(name string) *testPanel { return &testPanel{f: f, guid: "guid-" + name} }

type panelReply struct {
	status  int
	header  http.Header
	Success bool            `json:"success"`
	Code    string          `json:"code"`
	Msg     string          `json:"msg"`
	Obj     json.RawMessage `json:"obj"`
}

func (p *testPanel) call(t *testing.T, method, path, contentType, body string) panelReply {
	t.Helper()
	req, err := http.NewRequest(method, p.f.node.srv.URL+"/panel/api/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+p.f.token)
	req.Header.Set(wirecodec.MasterPushHeader, "1")
	if p.guid != "" {
		req.Header.Set(wirecodec.MasterGuidHeader, p.guid)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := panelReply{status: res.StatusCode, header: res.Header}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (p *testPanel) ok(t *testing.T, method, path, contentType, body string) panelReply {
	t.Helper()
	reply := p.call(t, method, path, contentType, body)
	if reply.status != http.StatusOK || !reply.Success {
		t.Fatalf("%s %s: HTTP %d success=%v msg=%q", method, path, reply.status, reply.Success, reply.Msg)
	}
	return reply
}

// push replaces the inbound's roster the way a panel's reconcile does.
func (p *testPanel) push(t *testing.T, removed []string, clients ...string) {
	t.Helper()
	p.reconcile(t, removed, nil, clients...)
}

// reconcile also names the clients the panel knows only from this node.
func (p *testPanel) reconcile(t *testing.T, removed, mirrored []string, clients ...string) {
	t.Helper()
	form := url.Values{
		"remark": {"shared"}, "enable": {"true"}, "port": {strconv.Itoa(p.f.inbound.Port)}, "protocol": {"vless"}, "tag": {"node-in"},
		"settings":       {`{"decryption":"none","clients":[` + strings.Join(clients, ",") + `]}`},
		"streamSettings": {`{"network":"tcp","security":"none"}`}, "sniffing": {`{}`},
		"rosterScoped": {"true"}, "removedClients": removed, "mirroredClients": mirrored,
	}
	p.ok(t, http.MethodPost, "inbounds/update/"+strconv.Itoa(p.f.inbound.Id), "application/x-www-form-urlencoded", form.Encode())
}

// fullReplace is the push of a panel too old to say what it removed.
func (p *testPanel) fullReplace(t *testing.T, clients ...string) {
	t.Helper()
	form := url.Values{
		"remark": {"shared"}, "enable": {"true"}, "port": {strconv.Itoa(p.f.inbound.Port)}, "protocol": {"vless"}, "tag": {"node-in"},
		"settings":       {`{"decryption":"none","clients":[` + strings.Join(clients, ",") + `]}`},
		"streamSettings": {`{"network":"tcp","security":"none"}`}, "sniffing": {`{}`},
	}
	p.ok(t, http.MethodPost, "inbounds/update/"+strconv.Itoa(p.f.inbound.Id), "application/x-www-form-urlencoded", form.Encode())
}

func (p *testPanel) add(t *testing.T, email, uuid string) panelReply {
	t.Helper()
	return p.call(t, http.MethodPost, "clients/add", "application/json",
		`{"client":`+panelClient(email, uuid)+`,"inboundIds":[`+strconv.Itoa(p.f.inbound.Id)+`]}`)
}

func (p *testPanel) declare(t *testing.T, epoch int, emailThenUUID ...string) panelReply {
	t.Helper()
	body := runtime.PanelDeclare{Epoch: epoch, Clients: []runtime.DeclaredClient{}}
	for i := 0; i+1 < len(emailThenUUID); i += 2 {
		body.Clients = append(body.Clients, runtime.DeclaredClient{
			Email:    emailThenUUID[i],
			Inbounds: []runtime.DeclaredInbound{{Tag: "node-in", Credential: runtime.CredentialDigest(emailThenUUID[i+1])}},
		})
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return p.call(t, http.MethodPost, "nodes/panel/declare", "application/json", string(raw))
}

// sees asserts the client names this panel is told about.
func (p *testPanel) sees(t *testing.T, want ...string) {
	t.Helper()
	reply := p.ok(t, http.MethodGet, "inbounds/list", "", "")
	var inbounds []struct {
		Settings    json.RawMessage `json:"settings"`
		ClientStats []struct {
			Email string `json:"email"`
		} `json:"clientStats"`
	}
	if err := json.Unmarshal(reply.Obj, &inbounds); err != nil || len(inbounds) != 1 {
		t.Fatalf("list: %v %s", err, reply.Obj)
	}
	wantEmails(t, p.guid+" settings", emailsOfSettings(t, inbounds[0].Settings), want...)
	for _, stat := range inbounds[0].ClientStats {
		if !slices.Contains(want, stat.Email) {
			t.Fatalf("%s sees the stats of %q", p.guid, stat.Email)
		}
	}
}

func emailsOfSettings(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(text)
	}
	var settings struct {
		Clients []struct {
			Email string `json:"email"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("settings: %v %s", err, raw)
	}
	out := []string{}
	for _, client := range settings.Clients {
		out = append(out, client.Email)
	}
	slices.Sort(out)
	return out
}

// has asserts the names stored on the node's inbound and, optionally, one secret.
func (f *panelFixture) has(t *testing.T, want ...string) {
	t.Helper()
	var inbound model.Inbound
	if err := database.GetDB().First(&inbound, f.inbound.Id).Error; err != nil {
		t.Fatal(err)
	}
	wantEmails(t, "stored", emailsOfSettings(t, json.RawMessage(inbound.Settings)), want...)
}

func (f *panelFixture) uuidOf(t *testing.T, email string) string {
	t.Helper()
	var record model.ClientRecord
	if err := database.GetDB().Where("email = ?", email).First(&record).Error; err != nil {
		t.Fatalf("record %s: %v", email, err)
	}
	return record.UUID
}

func (f *panelFixture) row(t *testing.T, p *testPanel) model.NodePanel {
	t.Helper()
	var row model.NodePanel
	if err := database.GetDB().Where("guid = ?", p.guid).First(&row).Error; err != nil {
		t.Fatalf("panel row %s: %v", p.guid, err)
	}
	return row
}

func wantEmails(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

// twoPanels connects a and b, each declared, with one client each: alice and bob.
func twoPanels(t *testing.T) (*panelFixture, *testPanel, *testPanel) {
	t.Helper()
	f := newPanelFixture(t)
	a, b := f.panel("a"), f.panel("b")
	a.declare(t, 1)
	b.declare(t, 1)
	a.push(t, nil, panelClient("alice", uuidA))
	b.push(t, nil, panelClient("bob", uuidBob))
	f.has(t, "alice", "bob", "local")
	return f, a, b
}

func TestConnectedPanelsSeeAndRemoveOnlyTheirOwnClients(t *testing.T) {
	f, a, b := twoPanels(t)
	a.sees(t, "alice", "local")
	b.sees(t, "bob", "local")

	// Naming another panel's client as removed, or replacing the whole roster, leaves it.
	a.push(t, []string{"bob", "alice"})
	f.has(t, "bob", "local")
	a.fullReplace(t)
	f.has(t, "bob")
	b.sees(t, "bob")
}

func TestConnectedPanelCannotTakeAnotherPanelsName(t *testing.T) {
	f, a, b := twoPanels(t)

	reply := b.add(t, "alice", uuidB)
	if reply.Success || reply.Code != wirecodec.ClientNameTakenCode || reply.Msg != model.NameUsedByPanel {
		t.Fatalf("add of a taken name = %+v", reply)
	}
	b.push(t, nil, panelClient("bob", uuidBob), panelClient("alice", uuidB))
	if got := f.uuidOf(t, "alice"); got != uuidA {
		t.Fatalf("alice now has %s", got)
	}
	b.sees(t, "bob", "local")
	rows, err := f.panels.Conflicts(f.row(t, b).Id)
	if err != nil || len(rows) != 1 || rows[0].Email != "alice" || rows[0].Reason != model.NameUsedByPanel {
		t.Fatalf("conflicts = %+v, %v", rows, err)
	}

	// The node's own client is as safe, under its own reason.
	reply = a.add(t, "local", uuidA)
	if reply.Code != wirecodec.ClientNameTakenCode || reply.Msg != model.NameUsedOnNode || f.uuidOf(t, "local") != uuidLocal {
		t.Fatalf("add over the node's own client = %+v", reply)
	}
}

func TestConnectedPanelsShareAClientWithTheSameSecret(t *testing.T) {
	f, a, b := twoPanels(t)
	if reply := b.add(t, "alice", uuidA); !reply.Success {
		t.Fatalf("add with the same secret = %+v", reply)
	}
	b.sees(t, "alice", "bob", "local")

	// Neither rewrites it, and it stays while one of them still has it.
	b.ok(t, http.MethodPost, "clients/del/alice", "", "")
	f.has(t, "alice", "bob", "local")
	a.push(t, []string{"alice"})
	f.has(t, "bob", "local")
}

func TestRequestWithoutPanelGuidBehavesAsBefore(t *testing.T) {
	f := newPanelFixture(t)
	anonymous := f.panel("")
	anonymous.guid = ""
	anonymous.fullReplace(t, panelClient("alice", uuidA))
	f.has(t, "alice")
	var panels int64
	if database.GetDB().Model(&model.NodePanel{}).Count(&panels); panels != 0 {
		t.Fatalf("%d panels registered without a GUID", panels)
	}
}

func TestSingleConnectedPanelManagesItsClientsAsBefore(t *testing.T) {
	f := newPanelFixture(t)
	a := f.panel("a")
	a.declare(t, 1)
	a.push(t, nil, panelClient("alice", uuidA))
	f.has(t, "alice", "local")
	// Re-keying and removing its own client, and keeping the node's own.
	a.push(t, nil, panelClient("alice", uuidB))
	if got := f.uuidOf(t, "alice"); got != uuidB {
		t.Fatalf("own client keeps %s after a re-key", got)
	}
	a.push(t, nil)
	f.has(t, "local")
	a.sees(t, "local")
}

func TestPanelThatNeverDeclaredSeesEverythingButHarmsNothing(t *testing.T) {
	f, _, b := twoPanels(t)
	old := f.panel("old")
	old.push(t, nil, panelClient("carol", uuidB))
	old.sees(t, "alice", "bob", "carol", "local")

	old.fullReplace(t, panelClient("alice", uuidB), panelClient("bob", uuidBob))
	f.has(t, "alice", "bob")
	if got := f.uuidOf(t, "alice"); got != uuidA {
		t.Fatalf("an old panel rewrote alice: %s", got)
	}
	// A stale copy in a full roster is not a claim, so it cannot outlive its owner.
	b.push(t, []string{"bob"})
	old.push(t, []string{"bob"})
	f.has(t, "alice")
}

func TestDeclareClaimsOnlyClientsWithTheSameSecret(t *testing.T) {
	f := newPanelFixture(t)
	a, b := f.panel("a"), f.panel("b")
	a.fullReplace(t, panelClient("local", uuidLocal), panelClient("alice", uuidA))
	if err := database.GetDB().Where("1 = 1").Delete(&model.NodePanelClient{}).Error; err != nil {
		t.Fatal(err)
	}

	if reply := a.declare(t, 7, "alice", uuidA); reply.Success {
		t.Fatal("a declaration for another epoch was accepted")
	}
	for range 2 {
		if reply := a.declare(t, 1, "alice", uuidA, "local", uuidB, "ghost", uuidB); !reply.Success {
			t.Fatalf("declare: %+v", reply)
		}
	}
	rows, err := f.panels.Conflicts(f.row(t, a).Id)
	if err != nil || len(rows) != 1 || rows[0].Email != "local" || rows[0].Reason != model.NameUsedOnNode {
		t.Fatalf("conflicts = %+v, %v", rows, err)
	}
	b.declare(t, 1)
	b.sees(t, "local")
	a.sees(t, "alice", "local")
}

func TestDisconnectingAPanelRemovesOnlyWhatItAlonePutThere(t *testing.T) {
	f, a, b := twoPanels(t)
	if reply := a.add(t, "bob", uuidBob); !reply.Success {
		t.Fatalf("share bob: %+v", reply)
	}
	id := f.row(t, a).Id
	views, err := f.panels.Panels()
	if err != nil || len(views) != 2 || views[0].ClientCount != 2 || views[0].ExclusiveCount != 1 {
		t.Fatalf("panels before the cut = %+v, %v", views, err)
	}
	removed, _, err := f.panels.Disconnect(t.Context(), id)
	if err != nil || removed != 1 {
		t.Fatalf("disconnect removed %d, %v", removed, err)
	}
	f.has(t, "bob", "local")
	for _, call := range []panelReply{
		a.call(t, http.MethodGet, "inbounds/list", "", ""),
		a.add(t, "alice", uuidA),
		a.declare(t, 1),
	} {
		if call.status != http.StatusForbidden || call.Code != wirecodec.PanelDisconnectedCode {
			t.Fatalf("a disconnected panel got HTTP %d %q", call.status, call.Code)
		}
	}
	b.sees(t, "bob", "local")

	if err := f.panels.Connect(id); err != nil {
		t.Fatal(err)
	}
	reply := a.ok(t, http.MethodGet, "inbounds/list", "", "")
	if got := reply.header.Get(wirecodec.PanelEpochHeader); got != "2" {
		t.Fatalf("epoch after reconnect = %q", got)
	}
	a.declare(t, 2)
	a.push(t, nil, panelClient("alice", uuidA))
	f.has(t, "alice", "bob", "local")
}

func TestDeletingAnInboundOthersUseRemovesOnlyTheCallersClients(t *testing.T) {
	f, a, b := twoPanels(t)
	a.ok(t, http.MethodPost, "inbounds/del/"+strconv.Itoa(f.inbound.Id), "", "")
	f.has(t, "bob", "local")

	// With nobody else on it the delete is the ordinary one.
	b.ok(t, http.MethodPost, "inbounds/del/"+strconv.Itoa(f.inbound.Id), "", "")
	var inbounds int64
	if database.GetDB().Model(&model.Inbound{}).Count(&inbounds); inbounds != 0 {
		t.Fatalf("%d inbounds left", inbounds)
	}
}

func TestSetPanelMovesAClientWithoutRemovingIt(t *testing.T) {
	f, a, b := twoPanels(t)
	if err := f.panels.Assign([]string{"local", "alice"}, f.row(t, b).Id); err != nil {
		t.Fatal(err)
	}
	f.has(t, "alice", "bob", "local")
	a.sees(t)
	b.sees(t, "alice", "bob", "local")
	// The former owner's next full roster must not take them back or remove them.
	a.reconcile(t, nil, []string{"alice", "local"}, panelClient("alice", uuidA))
	f.has(t, "alice", "bob", "local")
	a.sees(t)

	if err := f.panels.Assign([]string{"local"}, 0); err != nil {
		t.Fatal(err)
	}
	a.sees(t, "local")
}

// secondInbound adds another node inbound and returns it with a push for it.
func secondInbound(t *testing.T) (*model.Inbound, func(p *testPanel, clients ...string)) {
	t.Helper()
	inbound, _, err := (&service.InboundService{}).AddInbound(&model.Inbound{
		UserId: 1, Remark: "other", Enable: true, Port: 24002, Protocol: model.VLESS, Tag: "node-other",
		Settings: `{"decryption":"none","clients":[]}`, StreamSettings: `{"network":"tcp","security":"none"}`, Sniffing: `{}`,
	})
	if err != nil {
		t.Fatalf("add second inbound: %v", err)
	}
	return inbound, func(p *testPanel, clients ...string) {
		t.Helper()
		form := url.Values{
			"remark": {"other"}, "enable": {"true"}, "port": {"24002"}, "protocol": {"vless"}, "tag": {"node-other"},
			"settings":       {`{"decryption":"none","clients":[` + strings.Join(clients, ",") + `]}`},
			"streamSettings": {`{"network":"tcp","security":"none"}`}, "sniffing": {`{}`}, "rosterScoped": {"true"},
		}
		p.ok(t, http.MethodPost, "inbounds/update/"+strconv.Itoa(inbound.Id), "application/x-www-form-urlencoded", form.Encode())
	}
}

func attachedTo(t *testing.T, inboundID int) []string {
	t.Helper()
	emails := []string{}
	if err := database.GetDB().Table("client_inbounds AS link").Joins("JOIN clients AS client ON client.id = link.client_id").
		Where("link.inbound_id = ?", inboundID).Order("client.email").Pluck("client.email", &emails).Error; err != nil {
		t.Fatal(err)
	}
	return emails
}

func TestConnectedPanelRosterCannotBringATakenNameToAnotherInbound(t *testing.T) {
	f, a, b := twoPanels(t)
	other, push := secondInbound(t)

	push(b, panelClient("alice", uuidB), panelClient("local", uuidB))
	wantEmails(t, "second inbound", attachedTo(t, other.Id))
	rows, err := f.panels.Conflicts(f.row(t, b).Id)
	if err != nil || len(rows) != 2 || rows[0].Reason != model.NameUsedByPanel || rows[1].Reason != model.NameUsedOnNode {
		t.Fatalf("conflicts = %+v, %v", rows, err)
	}
	// Alice's owner may put it there.
	push(a, panelClient("alice", uuidA))
	wantEmails(t, "second inbound", attachedTo(t, other.Id), "alice")
}

func TestSharedClientSurvivesEitherPanelRemovingIt(t *testing.T) {
	f, a, b := twoPanels(t)
	if reply := b.add(t, "alice", uuidA); !reply.Success {
		t.Fatalf("share alice: %+v", reply)
	}
	a.push(t, []string{"alice"})
	f.has(t, "alice", "bob", "local")
	b.sees(t, "alice", "bob", "local")
	a.sees(t, "local")
}

func TestPushAlreadyInFlightWhenAPanelIsDisconnectedChangesNothing(t *testing.T) {
	f, a, _ := twoPanels(t)
	id := f.row(t, a).Id
	if _, _, err := f.panels.Disconnect(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	stale := *f.inbound
	stale.Settings = `{"decryption":"none","clients":[` + panelClient("alice", uuidA) + `]}`
	svc := &service.InboundService{FromNodeSync: true, MasterGuid: a.guid, Panel: &service.PanelPush{Id: id, Declared: true}}
	if _, _, err := svc.UpdateInbound(&stale); !errors.Is(err, service.ErrPanelDisconnected) {
		t.Fatalf("in-flight push = %v", err)
	}
	f.has(t, "bob", "local")
}

func TestClientsPageShowsAndFiltersByConnectedPanel(t *testing.T) {
	f, a, b := twoPanels(t)
	bID := f.row(t, b).Id
	list := func(filter string) (names []string) {
		page, err := (&service.ClientService{}).ListPaged(&service.InboundService{}, nil, service.ClientPageParams{Panel: filter})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Panels) != 2 {
			t.Fatalf("panels = %+v", page.Panels)
		}
		names = []string{}
		for _, item := range page.Items {
			if item.Email == "bob" && !slices.Equal(item.Panels, []int{bID}) {
				t.Fatalf("bob's panels = %v", item.Panels)
			}
			names = append(names, item.Email)
		}
		slices.Sort(names)
		return names
	}
	wantEmails(t, "all", list(""), "alice", "bob", "local")
	wantEmails(t, "b", list(strconv.Itoa(bID)), "bob")
	wantEmails(t, "none", list("none"), "local")
	wantEmails(t, "b or none", list("none,"+strconv.Itoa(bID)), "bob", "local")

	// Handing a client to a disconnected panel would have it removed by the cleanup.
	aID := f.row(t, a).Id
	if _, _, err := f.panels.Disconnect(t.Context(), aID); err != nil {
		t.Fatal(err)
	}
	if err := f.panels.Assign([]string{"local"}, aID); err == nil {
		t.Fatal("a disconnected panel was given a client")
	}
}

func TestAddingAnUnownedClientWhereItAlreadyIsDoesNotClaimIt(t *testing.T) {
	f := newPanelFixture(t)
	a, b := f.panel("a"), f.panel("b")
	a.declare(t, 1)
	b.declare(t, 1)
	a.add(t, "local", uuidLocal)
	b.sees(t, "local")
}

// contractRemote is a panel's own client of the fixture node.
func contractRemote(t *testing.T, f *panelFixture) *runtime.Remote {
	t.Helper()
	address, err := url.Parse(f.node.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(address.Port())
	if err != nil {
		t.Fatal(err)
	}
	return runtime.NewRemote(&model.Node{
		Id: 1, Name: "node", Scheme: address.Scheme, Address: address.Hostname(), Port: port, BasePath: "/",
		ApiToken: f.token, Enable: true, AllowPrivateAddress: true, TlsVerifyMode: "verify",
	}, nil)
}

// A panel that missed the epoch would adopt other panels' clients before declaring.
func TestEveryTrafficSnapshotCarriesThePanelEpoch(t *testing.T) {
	f := newPanelFixture(t)
	remote := contractRemote(t, f)
	// The first poll is the plain lists; it teaches the panel the compact snapshot.
	for poll := 1; poll <= 3; poll++ {
		snap, err := remote.FetchTrafficSnapshot(t.Context())
		if err != nil {
			t.Fatalf("poll %d: %v", poll, err)
		}
		if snap.PanelEpoch != 1 || len(snap.Inbounds) != 1 {
			t.Fatalf("poll %d: epoch = %d, inbounds = %d, want 1 and 1", poll, snap.PanelEpoch, len(snap.Inbounds))
		}
	}
}

// claimants lists the panels, by GUID, that claim a client.
func claimants(t *testing.T, email string) []string {
	t.Helper()
	guids := []string{}
	if err := database.GetDB().Table("node_panel_clients AS claim").
		Joins("JOIN clients AS client ON client.id = claim.client_id").
		Joins("JOIN node_panels AS panel ON panel.id = claim.panel_id").
		Where("client.email = ?", email).Distinct().Order("panel.guid").Pluck("panel.guid", &guids).Error; err != nil {
		t.Fatal(err)
	}
	return guids
}

func TestUpgradedPanelsNeverClaimEachOthersStaleCopies(t *testing.T) {
	f := newPanelFixture(t)
	before := f.panel("")
	before.guid = ""
	alice, bob, local := panelClient("alice", uuidA), panelClient("bob", uuidBob), panelClient("local", uuidLocal)
	// Both panels adopted everything while the node did not tell them apart.
	before.push(t, nil, local, alice, bob)
	a, b := f.panel("a"), f.panel("b")

	a.declare(t, 1, "alice", uuidA)
	a.reconcile(t, nil, []string{"bob", "local"}, local, alice, bob)
	b.declare(t, 1, "bob", uuidBob)
	b.reconcile(t, nil, []string{"alice", "local"}, local, alice, bob)
	a.reconcile(t, nil, []string{"bob", "local"}, local, alice, bob)
	wantEmails(t, "alice's panels", claimants(t, "alice"), "guid-a")
	wantEmails(t, "bob's panels", claimants(t, "bob"), "guid-b")

	if _, _, err := f.panels.Disconnect(t.Context(), f.row(t, a).Id); err != nil {
		t.Fatal(err)
	}
	// b had an unsent change and still holds its copy of alice.
	b.reconcile(t, nil, []string{"alice", "local"}, local, alice, bob)
	f.has(t, "bob", "local")
}

func TestOnlyPanelStillRestoresWhatTheNodeLost(t *testing.T) {
	f := newPanelFixture(t)
	a := f.panel("a")
	a.declare(t, 1)
	a.reconcile(t, nil, []string{"lost"}, panelClient("local", uuidLocal), panelClient("lost", uuidB))
	f.has(t, "local", "lost")
}

func TestFullRosterSharesAClientWithTheSameSecret(t *testing.T) {
	f, a, b := twoPanels(t)
	other, push := secondInbound(t)
	// Added to the panel while it was offline, so only the full roster carries it.
	b.push(t, nil, panelClient("bob", uuidBob), panelClient("alice", uuidA))
	push(b, panelClient("alice", uuidA))
	wantEmails(t, "alice's panels", claimants(t, "alice"), "guid-a", "guid-b")
	wantEmails(t, "second inbound", attachedTo(t, other.Id), "alice")
	if rows, err := f.panels.Conflicts(f.row(t, b).Id); err != nil || len(rows) != 0 {
		t.Fatalf("conflicts = %+v, %v", rows, err)
	}
	a.push(t, []string{"alice"})
	f.has(t, "alice", "bob", "local")

	old := f.panel("old")
	old.push(t, nil, panelClient("bob", uuidBob))
	wantEmails(t, "bob's panels", claimants(t, "bob"), "guid-b")
}

// The protobuf push has no field for the copies, so it must not drop them on the way.
func TestMirroredCopiesReachTheNodeThroughAPanelsPush(t *testing.T) {
	f, a, _ := twoPanels(t)
	if _, _, err := f.panels.Disconnect(t.Context(), f.row(t, a).Id); err != nil {
		t.Fatal(err)
	}
	remote := contractRemote(t, f)
	if _, err := remote.FetchTrafficSnapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	next := *f.inbound
	next.RosterScoped, next.MirroredClients = true, []string{"alice"}
	next.Settings = `{"decryption":"none","clients":[` + panelClient("alice", uuidA) + `]}`
	if err := remote.UpdateInbound(t.Context(), f.inbound, &next); err != nil {
		t.Fatal(err)
	}
	f.has(t, "bob", "local")
}

func TestPanelsSeeOnlyTheirOwnProxyAccounts(t *testing.T) {
	f, a, b := twoPanels(t)
	proxy, _, err := (&service.InboundService{}).AddInbound(&model.Inbound{
		UserId: 1, Remark: "proxy", Enable: true, Port: 24003, Protocol: model.Mixed, Tag: "node-proxy",
		Settings: `{"auth":"password","accounts":[{"user":"root","pass":"p0"}]}`,
	})
	if err != nil {
		t.Fatalf("add proxy inbound: %v", err)
	}
	push := func(p *testPanel, users ...string) {
		t.Helper()
		var accounts []string
		for _, user := range users {
			accounts = append(accounts, `{"user":"`+user+`","pass":"p-`+user+`"}`)
		}
		form := url.Values{
			"remark": {"proxy"}, "enable": {"true"}, "port": {"24003"}, "protocol": {"mixed"}, "tag": {"node-proxy"},
			"settings": {`{"auth":"password","accounts":[` + strings.Join(accounts, ",") + `]}`}, "rosterScoped": {"true"},
		}
		p.ok(t, http.MethodPost, "inbounds/update/"+strconv.Itoa(proxy.Id), "application/x-www-form-urlencoded", form.Encode())
	}
	stored := func() []string {
		t.Helper()
		var inbound model.Inbound
		if err := database.GetDB().First(&inbound, proxy.Id).Error; err != nil {
			t.Fatal(err)
		}
		return accountUsers(t, json.RawMessage(inbound.Settings))
	}
	seen := func(p *testPanel) []string {
		t.Helper()
		var inbounds []struct {
			Tag      string          `json:"tag"`
			Settings json.RawMessage `json:"settings"`
		}
		if err := json.Unmarshal(p.ok(t, http.MethodGet, "inbounds/list", "", "").Obj, &inbounds); err != nil {
			t.Fatal(err)
		}
		for _, inbound := range inbounds {
			if inbound.Tag == "node-proxy" {
				return accountUsers(t, inbound.Settings)
			}
		}
		return nil
	}

	push(a, "root", "ann")
	push(b, "root", "ben")
	wantEmails(t, "stored accounts", stored(), "ann", "ben", "root")
	wantEmails(t, "a sees", seen(a), "ann", "root")
	wantEmails(t, "b sees", seen(b), "ben", "root")

	if _, _, err := f.panels.Disconnect(t.Context(), f.row(t, a).Id); err != nil {
		t.Fatal(err)
	}
	wantEmails(t, "after cutting a", stored(), "ben", "root")
}

func accountUsers(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(text)
	}
	var settings struct {
		Accounts []struct {
			User string `json:"user"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("settings %s: %v", raw, err)
	}
	users := []string{}
	for _, account := range settings.Accounts {
		users = append(users, account.User)
	}
	slices.Sort(users)
	return users
}

func TestInboundAPanelDeletedStaysGoneForItWhileOthersUseIt(t *testing.T) {
	f, a, b := twoPanels(t)
	listed := func(p *testPanel) int {
		t.Helper()
		var inbounds, catalog []json.RawMessage
		if err := json.Unmarshal(p.ok(t, http.MethodGet, "inbounds/list", "", "").Obj, &inbounds); err != nil {
			t.Fatal(err)
		}
		// The catalog is what a panel's reconcile sweeps: a tag left there gets deleted again.
		if err := json.Unmarshal(p.ok(t, http.MethodGet, "inbounds/catalog", "", "").Obj, &catalog); err != nil {
			t.Fatal(err)
		}
		if len(catalog) != len(inbounds) {
			t.Fatalf("catalog has %d, list has %d", len(catalog), len(inbounds))
		}
		return len(inbounds)
	}
	a.ok(t, http.MethodPost, "inbounds/del/"+strconv.Itoa(f.inbound.Id), "", "")
	if listed(a) != 0 || listed(b) != 1 {
		t.Fatalf("after a's delete a lists %d, b lists %d", listed(a), listed(b))
	}
	// Switching the panel off and on gives the inbound back.
	id := f.row(t, a).Id
	if _, _, err := f.panels.Disconnect(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := f.panels.Connect(id); err != nil {
		t.Fatal(err)
	}
	a.declare(t, 2)
	if listed(a) != 1 {
		t.Fatalf("after switching a off and on it lists %d", listed(a))
	}
}

// Not only reconcile sends a whole roster: an ordinary inbound edit does too.
func TestEveryFullPushNamesTheCopies(t *testing.T) {
	f, a, _ := twoPanels(t)
	if _, _, err := f.panels.Disconnect(t.Context(), f.row(t, a).Id); err != nil {
		t.Fatal(err)
	}
	remote := contractRemote(t, f)
	if _, err := remote.FetchTrafficSnapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	hook := runtime.MirroredClients
	t.Cleanup(func() { runtime.MirroredClients = hook })
	runtime.MirroredClients = func(int, int) []string { return []string{"alice"} }

	next := *f.inbound
	next.Settings = `{"decryption":"none","clients":[` + panelClient("alice", uuidA) + `,` + panelClient("local", uuidLocal) + `]}`
	if err := remote.UpdateInbound(t.Context(), f.inbound, &next); err != nil {
		t.Fatal(err)
	}
	f.has(t, "bob", "local")
}

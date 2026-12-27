package web

import (
	"context"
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

type hubFixture struct {
	node    *nodeUnderContract
	hub     service.HubService
	inbound *model.Inbound
}

type hubPeer struct {
	f     *hubFixture
	id    int
	guid  string
	token string
}

func hubClient(email, uuid string) string {
	return `{"id":"` + uuid + `","email":"` + email + `","enable":true,"subId":"sub-` + email + `"}`
}

const (
	uuidLocal = "11111111-1111-4111-8111-111111111111"
	uuidA     = "22222222-2222-4222-8222-222222222222"
	uuidB     = "33333333-3333-4333-8333-333333333333"
	uuidBob   = "44444444-4444-4444-8444-444444444444"
)

func newHubFixture(t *testing.T) *hubFixture {
	t.Helper()
	f := &hubFixture{node: startContractNode(t)}
	inbound := &model.Inbound{
		UserId: 1, Remark: "shared", Enable: true, Port: 24001, Protocol: model.VLESS, Tag: "hub-in",
		Settings:       `{"decryption":"none","clients":[` + hubClient("local-1", uuidLocal) + `]}`,
		StreamSettings: `{"network":"tcp","security":"none"}`, Sniffing: `{}`,
	}
	created, _, err := (&service.InboundService{}).AddInbound(inbound)
	if err != nil {
		t.Fatalf("add hub inbound: %v", err)
	}
	f.inbound = created
	return f
}

func (f *hubFixture) connect(t *testing.T, name string) *hubPeer {
	t.Helper()
	code, err := f.hub.AddLink(name, f.node.srv.URL)
	if err != nil {
		t.Fatalf("add link %s: %v", name, err)
	}
	decoded, err := service.DecodeHubCode(code.Code)
	if err != nil {
		t.Fatalf("decode code: %v", err)
	}
	return &hubPeer{f: f, id: code.Id, guid: "guid-" + name, token: decoded.Token}
}

type hubReply struct {
	status  int
	header  http.Header
	Success bool            `json:"success"`
	Code    string          `json:"code"`
	Msg     string          `json:"msg"`
	Obj     json.RawMessage `json:"obj"`
}

func (p *hubPeer) call(t *testing.T, method, path, contentType, body string) hubReply {
	t.Helper()
	req, err := http.NewRequest(method, p.f.node.srv.URL+"/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set(wirecodec.MasterPushHeader, "1")
	req.Header.Set(wirecodec.MasterGuidHeader, p.guid)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := hubReply{status: res.StatusCode, header: res.Header}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (p *hubPeer) ok(t *testing.T, method, path, contentType, body string) hubReply {
	t.Helper()
	reply := p.call(t, method, path, contentType, body)
	if reply.status != http.StatusOK || !reply.Success {
		t.Fatalf("%s %s: HTTP %d success=%v msg=%q", method, path, reply.status, reply.Success, reply.Msg)
	}
	return reply
}

func (p *hubPeer) push(t *testing.T, port int, remark string, clients ...string) {
	t.Helper()
	form := url.Values{
		"remark": {remark}, "enable": {"true"}, "port": {strconv.Itoa(port)}, "protocol": {"vless"}, "tag": {"hub-in"},
		"settings":       {`{"decryption":"none","clients":[` + strings.Join(clients, ",") + `]}`},
		"streamSettings": {`{"network":"tcp","security":"none"}`}, "sniffing": {`{}`},
	}
	p.ok(t, http.MethodPost, "panel/api/inbounds/update/"+strconv.Itoa(p.f.inbound.Id), "application/x-www-form-urlencoded", form.Encode())
}

// listed returns the client names and stat names the peer is told about.
func (p *hubPeer) listed(t *testing.T) (settings, stats []string) {
	t.Helper()
	reply := p.ok(t, http.MethodGet, "panel/api/inbounds/list", "", "")
	var inbounds []struct {
		Settings    json.RawMessage `json:"settings"`
		ClientStats []struct {
			Email string `json:"email"`
		} `json:"clientStats"`
	}
	if err := json.Unmarshal(reply.Obj, &inbounds); err != nil || len(inbounds) != 1 {
		t.Fatalf("list: %v %s", err, reply.Obj)
	}
	for _, stat := range inbounds[0].ClientStats {
		stats = append(stats, stat.Email)
	}
	slices.Sort(stats)
	return emailsOfSettings(t, inbounds[0].Settings), stats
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
		t.Fatalf("settings %s: %v", raw, err)
	}
	out := []string{}
	for _, client := range settings.Clients {
		out = append(out, client.Email)
	}
	slices.Sort(out)
	return out
}

func (f *hubFixture) stored(t *testing.T) (model.Inbound, []string) {
	t.Helper()
	var inbound model.Inbound
	if err := database.GetDB().First(&inbound, f.inbound.Id).Error; err != nil {
		t.Fatal(err)
	}
	return inbound, emailsOfSettings(t, json.RawMessage(inbound.Settings))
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

func (p *hubPeer) sees(t *testing.T, want ...string) {
	t.Helper()
	settings, stats := p.listed(t)
	wantEmails(t, p.guid+" settings", settings, want...)
	for _, name := range stats {
		if !slices.Contains(want, name) {
			t.Fatalf("%s sees the stats of %q", p.guid, name)
		}
	}
}

func TestHubLinkSeesAndWritesOnlyItsOwnClients(t *testing.T) {
	f := newHubFixture(t)
	z1, z2 := f.connect(t, "z1"), f.connect(t, "z2")

	z1.sees(t)
	z1.push(t, f.inbound.Port, "shared", hubClient("a-1", uuidA))
	z2.push(t, f.inbound.Port, "shared", hubClient("b-1", uuidB))
	z1.sees(t, "a-1")
	z2.sees(t, "b-1")
	_, all := f.stored(t)
	wantEmails(t, "hub clients", all, "a-1", "b-1", "local-1")

	// Config fields of a pushed inbound are ignored, and an empty roster is z1's alone.
	z1.push(t, 24999, "renamed", hubClient("a-1", uuidA))
	if inbound, _ := f.stored(t); inbound.Port != f.inbound.Port || inbound.Remark != "shared" {
		t.Fatalf("a link changed the hub inbound: port %d remark %q", inbound.Port, inbound.Remark)
	}
	z1.ok(t, http.MethodPost, "panel/api/clients/del/local-1", "", "")
	z1.ok(t, http.MethodPost, "panel/api/clients/del/b-1", "", "")
	z1.ok(t, http.MethodPost, "panel/api/clients/update/local-1", "application/json", hubClient("local-1", uuidA))
	z1.ok(t, http.MethodPost, "panel/api/inbounds/del/"+strconv.Itoa(f.inbound.Id), "", "")
	_, all = f.stored(t)
	wantEmails(t, "hub clients", all, "b-1", "local-1")
	z1.sees(t)

	z1.ok(t, http.MethodPost, "panel/api/clients/add", "application/json",
		`{"client":`+hubClient("a-2", uuidA)+`,"inboundIds":[`+strconv.Itoa(f.inbound.Id)+`]}`)
	z1.sees(t, "a-2")
	z1.ok(t, http.MethodPost, "panel/api/clients/a-2/detach", "application/json", `{"inboundIds":[`+strconv.Itoa(f.inbound.Id)+`]}`)
	z1.sees(t)

	for _, route := range []string{"POST panel/api/setting/restartPanel", "POST panel/api/server/updatePanel", "GET panel/api/hub/links"} {
		method, path, _ := strings.Cut(route, " ")
		if reply := z1.call(t, method, path, "", ""); reply.status != http.StatusForbidden {
			t.Fatalf("%s answered HTTP %d, want 403", route, reply.status)
		}
	}
	if reply := z1.call(t, http.MethodGet, "panel/api/inbounds/trafficSnapshot", "", ""); reply.status != http.StatusNotFound {
		t.Fatalf("traffic snapshot answered HTTP %d, want 404", reply.status)
	}
	caps := z1.call(t, http.MethodGet, "panel/api/inbounds/list", "", "").header.Get(wirecodec.CapsHeader)
	if !strings.Contains(caps, wirecodec.CapHubLink) || strings.Contains(caps, "traffic-snapshot") || strings.Contains(caps, wirecodec.CapMasterRouting) {
		t.Fatalf("link caps = %q", caps)
	}
}

func TestHubRefusesTakenNamesAndSharesEqualCredentials(t *testing.T) {
	f := newHubFixture(t)
	z1, z2 := f.connect(t, "z1"), f.connect(t, "z2")

	z1.push(t, f.inbound.Port, "shared", hubClient("local-1", uuidA), hubClient("a-1", uuidA), hubClient("bob", uuidBob))
	z1.sees(t, "a-1", "bob")
	conflicts, err := f.hub.Conflicts(z1.id)
	if err != nil || len(conflicts) != 1 || conflicts[0].Email != "local-1" {
		t.Fatalf("conflicts = %+v, %v", conflicts, err)
	}
	z2.push(t, f.inbound.Port, "shared", hubClient("a-1", uuidB), hubClient("bob", uuidBob))
	z2.sees(t, "bob")

	links, err := f.hub.Links()
	if err != nil || len(links) != 2 || links[0].ClientCount != 2 || links[0].ConflictCount != 1 || links[1].ClientCount != 1 {
		t.Fatalf("links = %+v, %v", links, err)
	}

	removed, _, err := f.hub.Disconnect(context.Background(), z1.id)
	if err != nil || removed != 1 {
		t.Fatalf("disconnect removed %d, %v", removed, err)
	}
	_, all := f.stored(t)
	wantEmails(t, "after z1", all, "bob", "local-1")
	z2.sees(t, "bob")

	if _, _, err := f.hub.Disconnect(context.Background(), z2.id); err != nil {
		t.Fatal(err)
	}
	_, all = f.stored(t)
	wantEmails(t, "after z2", all, "local-1")
	var records []string
	if err := database.GetDB().Model(&model.ClientRecord{}).Order("email").Pluck("email", &records).Error; err != nil {
		t.Fatal(err)
	}
	wantEmails(t, "client records", records, "local-1")
}

// A client an ordinary node connection left on the hub becomes the link's.
func TestHubTakesOverItsOwnCopyOfALinksClient(t *testing.T) {
	f := newHubFixture(t)
	z1 := f.connect(t, "z1")
	z1.push(t, f.inbound.Port, "shared", hubClient("local-1", uuidLocal))
	z1.sees(t, "local-1")
	if conflicts, err := f.hub.Conflicts(z1.id); err != nil || len(conflicts) != 0 {
		t.Fatalf("conflicts = %+v, %v", conflicts, err)
	}
	if _, _, err := f.hub.Disconnect(context.Background(), z1.id); err != nil {
		t.Fatal(err)
	}
	_, all := f.stored(t)
	wantEmails(t, "after disconnect", all)
}

func TestHubDisconnectReconnectAndLeave(t *testing.T) {
	f := newHubFixture(t)
	z1 := f.connect(t, "z1")
	z1.push(t, f.inbound.Port, "shared", hubClient("a-1", uuidA))

	if _, _, err := f.hub.Disconnect(context.Background(), z1.id); err != nil {
		t.Fatal(err)
	}
	reply := z1.call(t, http.MethodGet, "panel/api/inbounds/list", "", "")
	if reply.status != http.StatusForbidden || reply.Code != wirecodec.HubDisconnectedCode {
		t.Fatalf("disconnected list: HTTP %d code %q", reply.status, reply.Code)
	}
	if reply := z1.call(t, http.MethodPost, "panel/api/hub/join", "", ""); reply.status != http.StatusForbidden {
		t.Fatalf("a panel the hub cut off joined again: HTTP %d", reply.status)
	}
	// A push that passed the gate before the cut is still refused by its own transaction.
	_, _, err := f.hub.ReplaceRoster(context.Background(), z1.id, f.inbound.Id, `{"clients":[`+hubClient("a-1", uuidA)+`]}`)
	if !errors.Is(err, service.ErrHubLinkInactive) {
		t.Fatalf("late push: %v", err)
	}

	if err := f.hub.Connect(z1.id); err != nil {
		t.Fatal(err)
	}
	if epoch := z1.ok(t, http.MethodGet, "panel/api/inbounds/list", "", "").header.Get(wirecodec.HubEpochHeader); epoch != "2" {
		t.Fatalf("epoch after reconnect = %q", epoch)
	}
	z1.push(t, f.inbound.Port, "shared", hubClient("a-1", uuidA))
	z1.sees(t, "a-1")

	z1.ok(t, http.MethodPost, "panel/api/hub/leave", "", "")
	_, all := f.stored(t)
	wantEmails(t, "after leave", all, "local-1")
	if reply := z1.call(t, http.MethodGet, "panel/api/inbounds/list", "", ""); reply.Code != wirecodec.HubDisconnectedCode {
		t.Fatalf("list after leave: HTTP %d code %q", reply.status, reply.Code)
	}
	z1.ok(t, http.MethodPost, "panel/api/hub/join", "", "")
	if epoch := z1.ok(t, http.MethodGet, "panel/api/inbounds/list", "", "").header.Get(wirecodec.HubEpochHeader); epoch != "3" {
		t.Fatalf("epoch after join = %q", epoch)
	}

	if _, err := f.hub.DeleteLink(context.Background(), z1.id); err != nil {
		t.Fatal(err)
	}
	if reply := z1.call(t, http.MethodGet, "panel/api/inbounds/list", "", ""); reply.status != http.StatusUnauthorized {
		t.Fatalf("deleted link: HTTP %d", reply.status)
	}
}

func TestHubLinkTokenIsBoundAndHiddenAndOrdinaryTokensAreUnchanged(t *testing.T) {
	f := newHubFixture(t)
	z1 := f.connect(t, "z1")
	z1.sees(t)

	other := *z1
	other.guid = "guid-other"
	if reply := other.call(t, http.MethodGet, "panel/api/inbounds/list", "", ""); reply.status != http.StatusForbidden || reply.Code != wirecodec.HubCodeInUseCode {
		t.Fatalf("second panel with the same code: HTTP %d code %q", reply.status, reply.Code)
	}

	tokens := &panel.ApiTokenService{}
	listed, err := tokens.List()
	if err != nil {
		t.Fatal(err)
	}
	var row model.ApiToken
	if err := database.GetDB().Where("name LIKE ?", "hub-link-%").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	for _, view := range listed {
		if view.Id == row.Id {
			t.Fatal("the link token is listed among API tokens")
		}
	}
	if err := tokens.Delete(row.Id); err != nil {
		t.Fatal(err)
	}
	z1.sees(t)

	plain, err := tokens.Create("plain", model.ApiScopeNodeSync, 0)
	if err != nil {
		t.Fatal(err)
	}
	master := &hubPeer{f: f, guid: "guid-master", token: plain.Token}
	z1.push(t, f.inbound.Port, "shared", hubClient("a-1", uuidA))
	settings, _ := master.listed(t)
	wantEmails(t, "plain token", settings, "a-1", "local-1")
	caps := master.ok(t, http.MethodGet, "panel/api/inbounds/list", "", "").header.Get(wirecodec.CapsHeader)
	if caps != wirecodec.NodeCaps {
		t.Fatalf("plain token caps = %q", caps)
	}
}

func (p *hubPeer) remote(t *testing.T) *runtime.Remote {
	t.Helper()
	u, err := url.Parse(p.f.node.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	return runtime.NewRemote(&model.Node{
		Id: 1, Name: "hub", Scheme: "http", Address: u.Hostname(), Port: port,
		BasePath: "/", ApiToken: p.token, Enable: true, AllowPrivateAddress: true, Hub: true,
	}, nil)
}

func TestHubNodeContract(t *testing.T) {
	for _, tc := range []struct {
		name          string
		stripProtobuf bool
	}{{name: "protobuf"}, {name: "legacy_json", stripProtobuf: true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHubFixture(t)
			f.node.stripProtobuf.Store(tc.stripProtobuf)
			rt := f.connect(t, "z1").remote(t)
			ctx := context.Background()

			refusedClient := &model.Inbound{
				Id: 9, Tag: "hub-in", Remark: "shared", Enable: true, Port: f.inbound.Port, Protocol: model.VLESS,
				Settings:       `{"decryption":"none","clients":[` + hubClient("local-1", uuidA) + `,` + hubClient("a-1", uuidB) + `]}`,
				StreamSettings: `{"network":"tcp","security":"none"}`, Sniffing: `{}`,
			}
			if err := rt.UpdateInbound(ctx, refusedClient, refusedClient); err != nil {
				t.Fatalf("push: %v", err)
			}
			snap, err := rt.FetchTrafficSnapshot(ctx)
			if err != nil {
				t.Fatalf("snapshot: %v", err)
			}
			if snap.HubEpoch != 1 || len(snap.HubRefused) != 1 || snap.HubRefused[0].Email != "local-1" ||
				snap.HubRefused[0].Reason != model.HubNameUsedOnHub || snap.HubLinkName != "z1" {
				t.Fatalf("epoch %d refused %+v", snap.HubEpoch, snap.HubRefused)
			}
			var told []string
			previous := runtime.OnHubRefusal
			runtime.OnHubRefusal = func(_ int, email, reason string) { told = append(told, email+" "+reason) }
			defer func() { runtime.OnHubRefusal = previous }()
			// One client at a time, the refusal comes back in the answer itself.
			if result, err := rt.AddClient(ctx, refusedClient, model.Client{Email: "local-1", ID: uuidA, Enable: true}); err != nil || result.DownstreamPending {
				t.Fatalf("refused add = %+v, %v", result, err)
			}
			if _, err := rt.UpdateUser(ctx, refusedClient, "a-1", model.Client{Email: "local-1", ID: uuidB, Enable: true}); err != nil {
				t.Fatalf("refused update = %v", err)
			}
			want := []string{"local-1 " + model.HubNameUsedOnHub, "local-1 " + model.HubNameUsedOnHub}
			if !slices.Equal(told, want) {
				t.Fatalf("told = %v, want %v", told, want)
			}
			if err := rt.HubClearRefused(ctx, []string{"local-1"}); err != nil {
				t.Fatalf("clear: %v", err)
			}
			if rows, err := rt.HubRefused(ctx); err != nil || len(rows) != 0 {
				t.Fatalf("refused after clear = %+v, %v", rows, err)
			}
			if err := rt.HubLeave(ctx); err != nil {
				t.Fatalf("leave: %v", err)
			}
			_, all := f.stored(t)
			wantEmails(t, "after leave", all, "local-1")
			if _, err := rt.ListInboundOptions(ctx); !runtime.IsHubDisconnected(err) {
				t.Fatalf("after leave: %v", err)
			}
			if err := rt.HubLeave(ctx); err != nil {
				t.Fatalf("leaving twice: %v", err)
			}
			if err := rt.HubJoin(ctx); err != nil {
				t.Fatalf("join: %v", err)
			}
		})
	}
}

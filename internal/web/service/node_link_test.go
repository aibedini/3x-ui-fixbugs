package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"

	"gorm.io/gorm"
)

const linkTestUUID = "22222222-2222-4222-8222-222222222222"

func linkSnapshot(epoch int, clients string, refused ...model.NodePanelConflict) *runtime.TrafficSnapshot {
	return &runtime.TrafficSnapshot{
		PanelEpoch: epoch,
		Refused:    refused,
		Inbounds: []*model.Inbound{{
			Tag: "node-in", Remark: "node", Enable: true, Port: 24001, Protocol: model.VLESS,
			Settings: `{"decryption":"none","clients":[` + clients + `]}`, StreamSettings: `{"network":"tcp"}`,
		}},
	}
}

func linkNodeRow(t *testing.T) model.Node {
	t.Helper()
	var node model.Node
	if err := database.GetDB().First(&node, 1).Error; err != nil {
		t.Fatal(err)
	}
	return node
}

func linkMerge(t *testing.T, snap *runtime.TrafficSnapshot) {
	t.Helper()
	if err := database.GetDB().Model(&model.Node{}).Where("id = ?", 1).Update("config_dirty", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := (&InboundService{}).SetRemoteTraffic(1, snap, false, false); err != nil {
		t.Fatalf("merge: %v", err)
	}
}

func linkAttached(t *testing.T) []string {
	t.Helper()
	emails := []string{}
	if err := database.GetDB().Table("client_inbounds AS link").Joins("JOIN clients AS client ON client.id = link.client_id").
		Joins("JOIN inbounds ON inbounds.id = link.inbound_id").Where("inbounds.node_id = ?", 1).
		Order("client.email").Pluck("client.email", &emails).Error; err != nil {
		t.Fatal(err)
	}
	return emails
}

func linkAttachAll(t *testing.T) {
	t.Helper()
	if _, err := AttachAllToNode(context.Background(), 1); err != nil {
		t.Fatalf("attach all: %v", err)
	}
}

func linkSettle(t *testing.T, snap *runtime.TrafficSnapshot) {
	t.Helper()
	if _, err := (&NodeService{}).SettleClientRefusals(context.Background(), 1, snap); err != nil {
		t.Fatalf("settle: %v", err)
	}
}

// setupLinkedNode is a panel that has declared to its node and has one client, alice.
func setupLinkedNode(t *testing.T) {
	t.Helper()
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	node := &model.Node{
		Id: 1, Name: "node", Scheme: "http", Address: "127.0.0.1", Port: 2053, BasePath: "/", ApiToken: "t",
		Enable: true, Status: "online", Guid: "node-guid", AttachAllClients: true, PanelEpoch: 1,
	}
	if err := database.GetDB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	linkMerge(t, linkSnapshot(1, ""))
	if err := database.GetDB().Create(&model.ClientRecord{
		Email: "alice", UUID: linkTestUUID, Enable: true, SubID: "s1", ReplicaProvenance: model.ClientReplicaProvenanceLocal,
	}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestRefusedClientIsDetachedButKeptAndReportedOnce(t *testing.T) {
	setupLinkedNode(t)
	linkAttachAll(t)
	if got := linkAttached(t); !slices.Equal(got, []string{"alice"}) {
		t.Fatalf("attached = %v", got)
	}

	// An empty roster nobody explains keeps the client and asks for a new push.
	linkMerge(t, linkSnapshot(1, ""))
	if got := linkAttached(t); len(got) != 1 {
		t.Fatalf("unexplained empty roster detached: %v", got)
	}
	if !linkNodeRow(t).ConfigDirty {
		t.Fatal("unexplained empty roster did not mark the node dirty")
	}

	// The node's own alice is listed, and must not become this panel's alice.
	theirs := `{"id":"99999999-9999-4999-8999-999999999999","email":"alice","enable":true}`
	refused := linkSnapshot(1, theirs, model.NodePanelConflict{Email: "alice", Reason: model.NameUsedOnNode})
	linkMerge(t, refused)
	if got := linkAttached(t); len(got) != 0 {
		t.Fatalf("refused client still attached: %v", got)
	}
	var record model.ClientRecord
	if err := database.GetDB().Where("email = ?", "alice").First(&record).Error; err != nil ||
		record.SyncOrphanedAt != 0 || record.UUID != linkTestUUID {
		t.Fatalf("the refused client must stay this panel's own: %+v, %v", record, err)
	}
	linkSettle(t, refused)
	linkAttachAll(t)
	if got := linkAttached(t); len(got) != 0 {
		t.Fatalf("refused client attached again: %v", got)
	}
	rows, err := (&NodeService{}).ClientRefusals()
	if err != nil || len(rows) != 1 || rows[0].Email != "alice" || rows[0].Reason != model.NameUsedOnNode || rows[0].Suggestion != "alice-2" {
		t.Fatalf("refusals = %+v, %v", rows, err)
	}
	// A name the node's admin gave this panel makes the suggestion say whose it is.
	refused.PanelName = "Office 1"
	linkSettle(t, refused)
	if rows, err := (&NodeService{}).ClientRefusals(); err != nil || len(rows) != 1 || rows[0].Suggestion != "alice-Office-1" {
		t.Fatalf("named suggestion = %+v, %v", rows, err)
	}

	// A rename is a new question, asked without anyone attaching the client again.
	if err := database.GetDB().Model(&record).Update("email", "alice-2").Error; err != nil {
		t.Fatal(err)
	}
	linkSettle(t, refused)
	if got := linkAttached(t); !slices.Equal(got, []string{"alice-2"}) {
		t.Fatalf("renamed client not put back: %v", got)
	}
}

func TestRefusalOfADetachedOrDeletedClientIsForgotten(t *testing.T) {
	setupLinkedNode(t)
	linkAttachAll(t)
	var inbound model.Inbound
	if err := database.GetDB().Where("node_id = ?", 1).First(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	refused := []model.NodePanelConflict{{Email: "alice", Reason: model.NameUsedOnNode}}
	record := func() {
		t.Helper()
		if err := runSerializedTx(func(tx *gorm.DB) error { return recordClientRefusals(tx, 1, refused) }); err != nil {
			t.Fatal(err)
		}
	}
	count := func() (rows int64) {
		database.GetDB().Model(&model.NodeClientRefusal{}).Count(&rows)
		return rows
	}
	record()
	if err := forgetClientRefusals(1, []int{inbound.Id}); err != nil {
		t.Fatal(err)
	}
	if count() != 0 {
		t.Fatalf("%d refusals after detach", count())
	}
	record()
	if err := database.GetDB().Where("email = ?", "alice").Delete(&model.ClientRecord{}).Error; err != nil {
		t.Fatal(err)
	}
	linkSettle(t, linkSnapshot(1, "", refused...))
	if count() != 0 {
		t.Fatalf("%d refusals after delete", count())
	}
}

func TestNothingIsAdoptedFromANodeBeforeDeclaringToIt(t *testing.T) {
	setupLinkedNode(t)
	linkAttachAll(t)
	// A reconnected node lists none of the clients and reports a new epoch.
	reconnected := linkSnapshot(2, "")
	reconnected.PanelFiltered = true
	linkMerge(t, reconnected)
	if got := linkAttached(t); len(got) != 1 {
		t.Fatalf("an undeclared epoch was adopted: %v", got)
	}
	if epoch := linkNodeRow(t).PanelEpoch; epoch != 1 {
		t.Fatalf("epoch = %d before any declaration", epoch)
	}
}

func TestDeclareSendsOnlyOwnClientsAndStoresTheEpochOnSuccess(t *testing.T) {
	setupLinkedNode(t)
	linkAttachAll(t)
	// bob is known only because the node listed him.
	linkMerge(t, linkSnapshot(1, `{"id":"`+linkTestUUID+`","email":"alice","enable":true,"subId":"s1"},`+
		`{"id":"33333333-3333-4333-8333-333333333333","email":"bob","enable":true,"subId":"s2"}`))
	if got := linkAttached(t); !slices.Equal(got, []string{"alice", "bob"}) {
		t.Fatalf("attached = %v", got)
	}

	var sent []runtime.PanelDeclare
	fail := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var declare runtime.PanelDeclare
		if err := json.Unmarshal(raw, &declare); err != nil {
			t.Errorf("declare body: %v", err)
		}
		sent = append(sent, declare)
		_, _ = io.WriteString(w, `{"success":true}`)
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	node := linkNodeRow(t)
	node.Address, node.Port, node.AllowPrivateAddress = u.Hostname(), port, true
	rt := runtime.NewRemote(&node, nil)

	if err := (&NodeService{}).DeclareToNode(context.Background(), &node, rt, 2); err == nil {
		t.Fatal("a failed declaration was reported as done")
	}
	if epoch := linkNodeRow(t).PanelEpoch; epoch != 1 {
		t.Fatalf("epoch = %d after a failed declaration", epoch)
	}
	fail = false
	if err := database.GetDB().Model(&model.Node{}).Where("id = ?", 1).Update("config_dirty", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := (&NodeService{}).DeclareToNode(context.Background(), &node, rt, 2); err != nil {
		t.Fatal(err)
	}
	want := runtime.PanelDeclare{Epoch: 2, Clients: []runtime.DeclaredClient{{
		Email:    "alice",
		Inbounds: []runtime.DeclaredInbound{{Tag: "node-in", Credential: runtime.CredentialDigest(linkTestUUID)}},
	}}}
	got, _ := json.Marshal(sent)
	expected, _ := json.Marshal([]runtime.PanelDeclare{want})
	if string(got) != string(expected) {
		t.Fatalf("declared %s, want %s", got, expected)
	}
	if after := linkNodeRow(t); after.PanelEpoch != 2 || !after.ConfigDirty {
		t.Fatalf("epoch %d dirty %v, want 2 and a pending push", after.PanelEpoch, after.ConfigDirty)
	}
}

func TestRenamingARefusedClientKeepsSubscriptionQuotaTrafficAndHistory(t *testing.T) {
	setupLinkedNode(t)
	db := database.GetDB()
	if err := db.Model(&model.ClientRecord{}).Where("email = ?", "alice").
		Updates(map[string]any{"total_gb": 1000, "expiry_time": 4102444800000}).Error; err != nil {
		t.Fatal(err)
	}
	linkAttachAll(t)
	if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", "alice").Updates(map[string]any{"up": 7, "down": 9}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ClientTrafficWindow{Email: "alice", At: 1, Up: 3, Down: 4, Reason: "reset"}).Error; err != nil {
		t.Fatal(err)
	}
	linkMerge(t, linkSnapshot(1, "", model.NodePanelConflict{Email: "alice", Reason: model.NameUsedByPanel}))

	_, failed, err := (&NodeService{}).RenameRefused(&ClientRename{NodeId: 1, Items: []ClientRenameItem{
		{Email: "alice", NewEmail: "alice-2"}, {Email: "nobody", NewEmail: "x"},
	}})
	if err != nil || len(failed) != 1 {
		t.Fatalf("rename: failed %v, %v", failed, err)
	}
	var record model.ClientRecord
	if err := db.Where("email = ?", "alice-2").First(&record).Error; err != nil {
		t.Fatal(err)
	}
	if record.SubID != "s1" || record.UUID != linkTestUUID || record.TotalGB != 1000 || record.ExpiryTime != 4102444800000 {
		t.Fatalf("renamed client = sub %q uuid %q quota %d expiry %d", record.SubID, record.UUID, record.TotalGB, record.ExpiryTime)
	}
	var traffic xray.ClientTraffic
	if err := db.Where("email = ?", "alice-2").First(&traffic).Error; err != nil || traffic.Up != 7 || traffic.Down != 9 {
		t.Fatalf("traffic = %+v, %v", traffic, err)
	}
	var windows int64
	if db.Model(&model.ClientTrafficWindow{}).Where("email = ?", "alice-2").Count(&windows); windows != 1 {
		t.Fatalf("history rows = %d", windows)
	}
	if got := linkAttached(t); !slices.Equal(got, []string{"alice-2"}) {
		t.Fatalf("attached after rename = %v", got)
	}
	if !linkNodeRow(t).ConfigDirty {
		t.Fatal("rename queued no push to the node")
	}
}

func TestAttachAllSkipsClientsKnownOnlyFromTheNode(t *testing.T) {
	setupLinkedNode(t)
	db := database.GetDB()
	nodeID := 1
	for _, row := range []any{
		&model.Inbound{Id: 20, NodeID: &nodeID, Tag: "node-other", Port: 24002, Protocol: model.VLESS, Settings: `{"clients":[]}`},
		&model.Inbound{Id: 21, Tag: "local-in", Port: 24003, Protocol: model.VLESS, Settings: `{"clients":[]}`},
		&model.ClientRecord{Id: 50, Email: "theirs", UUID: "50505050-5050-4050-8050-505050505050", Enable: true},
		&model.ClientRecord{Id: 51, Email: "mine", UUID: "51515151-5151-4151-8151-515151515151", Enable: true},
		&model.ClientInbound{ClientId: 50, InboundId: 20},
		&model.ClientInbound{ClientId: 51, InboundId: 20},
		&model.ClientInbound{ClientId: 51, InboundId: 21},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	linkAttachAll(t)
	var emails []string
	if err := db.Table("client_inbounds AS link").Joins("JOIN clients AS client ON client.id = link.client_id").
		Joins("JOIN inbounds ON inbounds.id = link.inbound_id").Where("inbounds.tag = ?", "node-in").
		Order("client.email").Pluck("client.email", &emails).Error; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(emails, []string{"alice", "mine"}) {
		t.Fatalf("attached = %v, want alice and mine", emails)
	}
}

func TestEmptyRosterIsBelievedWhenTheNodeHidSomething(t *testing.T) {
	setupLinkedNode(t)
	linkAttachAll(t)
	moved := linkSnapshot(1, "")
	moved.PanelFiltered = true
	linkMerge(t, moved)
	if got := linkAttached(t); len(got) != 0 {
		t.Fatalf("attached = %v after the node moved the client to another panel", got)
	}
}

func TestAddingANodeKeepsTheAttachAllSwitch(t *testing.T) {
	setupConflictDB(t)
	on, token := true, "token"
	view, err := (&NodeService{}).CreateFromRequest(&NodeMutationRequest{
		Name: "shared", Scheme: "http", Address: "192.0.2.10", Port: 2053, BasePath: "/",
		ApiToken: &token, AttachAllClients: &on,
	})
	if err != nil {
		t.Fatalf("add node: %v", err)
	}
	var stored model.Node
	if err := database.GetDB().First(&stored, view.Id).Error; err != nil {
		t.Fatalf("load node: %v", err)
	}
	if !stored.AttachAllClients || !view.AttachAllClients {
		t.Fatalf("attachAllClients stored = %v, returned = %v, want true", stored.AttachAllClients, view.AttachAllClients)
	}
}

func TestPushNamesTheClientsKnownOnlyFromTheNode(t *testing.T) {
	setupLinkedNode(t)
	db := database.GetDB()
	nodeID := 1
	for _, row := range []any{
		&model.Inbound{Id: 20, NodeID: &nodeID, Tag: "node-other", Port: 24002, Protocol: model.VLESS, Settings: `{"clients":[]}`},
		&model.Inbound{Id: 21, Tag: "local-in", Port: 24003, Protocol: model.VLESS, Settings: `{"clients":[]}`},
		&model.ClientRecord{Id: 50, Email: "theirs", Enable: true},
		&model.ClientRecord{Id: 51, Email: "mine", Enable: true},
		&model.ClientInbound{ClientId: 50, InboundId: 20},
		&model.ClientInbound{ClientId: 51, InboundId: 20},
		&model.ClientInbound{ClientId: 51, InboundId: 21},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	mirrored := runtime.MirroredClients(nodeID, 20)
	if !slices.Equal(mirrored, []string{"theirs"}) {
		t.Fatalf("mirrored = %v, want theirs", mirrored)
	}
}

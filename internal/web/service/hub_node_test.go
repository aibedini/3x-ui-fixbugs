package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

const hubTestUUID = "22222222-2222-4222-8222-222222222222"

func hubSnapshot(epoch int, clients string, refused ...model.HubLinkConflict) *runtime.TrafficSnapshot {
	return &runtime.TrafficSnapshot{
		HubEpoch:   epoch,
		HubRefused: refused,
		Inbounds: []*model.Inbound{{
			Tag: "hub-in", Remark: "hub", Enable: true, Port: 24001, Protocol: model.VLESS,
			Settings: `{"decryption":"none","clients":[` + clients + `]}`, StreamSettings: `{"network":"tcp"}`,
		}},
	}
}

func hubNodeRow(t *testing.T) model.Node {
	t.Helper()
	var node model.Node
	if err := database.GetDB().First(&node, 1).Error; err != nil {
		t.Fatal(err)
	}
	return node
}

func hubNodeMerge(t *testing.T, snap *runtime.TrafficSnapshot) {
	t.Helper()
	if err := database.GetDB().Model(&model.Node{}).Where("id = ?", 1).Update("config_dirty", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := (&InboundService{}).SetRemoteTraffic(1, snap, false, false); err != nil {
		t.Fatalf("merge: %v", err)
	}
}

func hubAttached(t *testing.T) []string {
	t.Helper()
	emails := []string{}
	if err := database.GetDB().Table("client_inbounds AS link").Joins("JOIN clients AS client ON client.id = link.client_id").
		Joins("JOIN inbounds ON inbounds.id = link.inbound_id").Where("inbounds.node_id = ?", 1).
		Order("client.email").Pluck("client.email", &emails).Error; err != nil {
		t.Fatal(err)
	}
	return emails
}

func hubAttachAll(t *testing.T, refused ...model.HubLinkConflict) {
	t.Helper()
	if _, err := AttachAllToHub(context.Background(), 1, refused); err != nil {
		t.Fatalf("attach all: %v", err)
	}
}

func setupHubNode(t *testing.T) {
	t.Helper()
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	node := &model.Node{
		Id: 1, Name: "hub", Scheme: "http", Address: "127.0.0.1", Port: 2053, BasePath: "/", ApiToken: "t",
		Enable: true, Status: "online", Guid: "hub-guid", Hub: true, AttachAllClients: true,
	}
	if err := database.GetDB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	hubNodeMerge(t, hubSnapshot(1, ""))
	if err := database.GetDB().Create(&model.ClientRecord{Email: "alice", UUID: hubTestUUID, Enable: true, SubID: "s1"}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestHubNodeAttachesClientsAndDropsOnlyRefusedOnes(t *testing.T) {
	setupHubNode(t)
	if epoch := hubNodeRow(t).HubEpoch; epoch != 1 {
		t.Fatalf("epoch after first sync = %d", epoch)
	}
	hubAttachAll(t)
	if got := hubAttached(t); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("attached = %v", got)
	}

	// An empty roster nobody explains keeps the client and asks for a new push.
	hubNodeMerge(t, hubSnapshot(1, ""))
	if got := hubAttached(t); len(got) != 1 {
		t.Fatalf("unexplained empty roster detached: %v", got)
	}
	if !hubNodeRow(t).ConfigDirty {
		t.Fatal("unexplained empty roster did not mark the node dirty")
	}

	refusal := model.HubLinkConflict{
		Email: "alice", Protocol: "vless",
		Credential: HubCredentialDigest(model.VLESS, model.Client{ID: hubTestUUID}),
	}
	hubNodeMerge(t, hubSnapshot(1, "", refusal))
	if got := hubAttached(t); len(got) != 0 {
		t.Fatalf("refused client still attached: %v", got)
	}
	var record model.ClientRecord
	if err := database.GetDB().Where("email = ?", "alice").First(&record).Error; err != nil || record.SyncOrphanedAt != 0 {
		t.Fatalf("the refused client must stay this panel's own: %+v, %v", record, err)
	}
	hubAttachAll(t, refusal)
	if got := hubAttached(t); len(got) != 0 {
		t.Fatalf("refused client attached again: %v", got)
	}

	// A new credential is a new question.
	if err := database.GetDB().Model(&record).Update("uuid", "33333333-3333-4333-8333-333333333333").Error; err != nil {
		t.Fatal(err)
	}
	hubAttachAll(t, refusal)
	if got := hubAttached(t); len(got) != 1 {
		t.Fatalf("changed client not attached: %v", got)
	}
}

func TestHubNodeNewEpochPushesBeforeItAdopts(t *testing.T) {
	setupHubNode(t)
	hubAttachAll(t)

	// A reconnected hub lists none of the clients, and says why with its epoch.
	hubNodeMerge(t, hubSnapshot(2, "", model.HubLinkConflict{Email: "alice"}))
	if got := hubAttached(t); len(got) != 1 {
		t.Fatalf("a new epoch adopted the emptied roster: %v", got)
	}
	node := hubNodeRow(t)
	if node.HubEpoch != 2 || !node.ConfigDirty {
		t.Fatalf("epoch %d dirty %v, want 2 and a pending push", node.HubEpoch, node.ConfigDirty)
	}
}

func TestHubNodeDeleteKeepsClients(t *testing.T) {
	setupHubNode(t)
	hubAttachAll(t)
	// Nothing listens on the node's port, so only a forced delete can proceed.
	if err := (&NodeService{}).DeleteHubNode(1, false); !errors.Is(err, ErrHubUnreachable) {
		t.Fatalf("delete with an unreachable hub = %v", err)
	}
	if err := (&NodeService{}).DeleteHubNode(1, true); err != nil {
		t.Fatalf("forced delete: %v", err)
	}
	var nodes, inbounds, clients int64
	db := database.GetDB()
	db.Model(&model.Node{}).Count(&nodes)
	db.Model(&model.Inbound{}).Count(&inbounds)
	db.Model(&model.ClientRecord{}).Count(&clients)
	if nodes != 0 || inbounds != 0 || clients != 1 {
		t.Fatalf("nodes %d inbounds %d clients %d, want 0 0 1", nodes, inbounds, clients)
	}
}

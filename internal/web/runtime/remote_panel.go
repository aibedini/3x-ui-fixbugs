package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
)

// PanelDeclare tells a node which of its clients are this panel's.
type PanelDeclare struct {
	Epoch   int              `json:"epoch"`
	Clients []DeclaredClient `json:"clients"`
}

// DeclaredClient is one of the panel's clients and where it is attached on the node.
type DeclaredClient struct {
	Email    string            `json:"email"`
	Inbounds []DeclaredInbound `json:"inbounds"`
}

// DeclaredInbound carries the digest of the secret the inbound's protocol uses.
type DeclaredInbound struct {
	Tag        string `json:"tag"`
	Credential string `json:"credential"`
}

// CredentialDigest is how a secret is compared without being sent.
func CredentialDigest(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])
}

// NodeInboundTag is the tag the node knows an inbound by.
func NodeInboundTag(nodeID int, tag string) string { return stripNodeInboundTagPrefix(nodeID, tag) }

var panelHostname = sync.OnceValue(func() string {
	name, _ := os.Hostname()
	return url.PathEscape(name)
})

// SetPanelIdentity tells a node which panel is calling it.
func SetPanelIdentity(header http.Header) {
	header.Set(wirecodec.MasterPushHeader, "1")
	if guid := currentMasterGuid(); guid != "" {
		header.Set(wirecodec.MasterGuidHeader, guid)
	}
	if name := panelHostname(); name != "" {
		header.Set(wirecodec.PanelHostHeader, name)
	}
}

// IsPanelDisconnected reports a node's refusal of a panel it has cut off.
func IsPanelDisconnected(err error) bool {
	var httpErr *remoteHTTPError
	return errors.As(err, &httpErr) && httpErr.apiCode == wirecodec.PanelDisconnectedCode
}

// DeclareClients sends the panel's clients on this node.
func (r *Remote) DeclareClients(ctx context.Context, declare PanelDeclare) error {
	_, err := r.do(ctx, http.MethodPost, "panel/api/nodes/panel/declare", declare)
	return err
}

// ClientRefusals lists the clients of this panel the node would not take.
func (r *Remote) ClientRefusals(ctx context.Context) ([]model.NodePanelConflict, error) {
	env, err := r.do(ctx, http.MethodGet, "panel/api/nodes/panel/refusals", nil)
	if err != nil {
		return nil, err
	}
	var rows []model.NodePanelConflict
	if err := json.Unmarshal(env.Obj, &rows); err != nil {
		return nil, fmt.Errorf("decode refused clients: %w", err)
	}
	return rows, nil
}

// ClearClientRefusals makes the node decide these clients again on the next push.
func (r *Remote) ClearClientRefusals(ctx context.Context, emails []string) error {
	_, err := r.do(ctx, http.MethodPost, "panel/api/nodes/panel/refusals/clear", map[string]any{"emails": emails})
	return err
}

// panelSnapshot adds what only a node that tracks its panels reports.
func (r *Remote) panelSnapshot(ctx context.Context, list *envelope, snap *TrafficSnapshot) error {
	if !slices.Contains(list.caps, wirecodec.CapPanelClients) {
		return nil
	}
	snap.PanelEpoch, snap.PanelName, snap.PanelFiltered = list.panelEpoch, list.panelName, list.panelFiltered
	if !list.panelRefused {
		return nil
	}
	var err error
	snap.Refused, err = r.ClientRefusals(ctx)
	return err
}

// OnClientRefusal records a client the node turned down while it was being pushed.
var OnClientRefusal func(nodeID int, email, reason string)

// clientRefused reports and absorbs a refusal: resending the same client cannot succeed.
func (r *Remote) clientRefused(email string, err error) bool {
	var apiErr *remoteAPIError
	if !errors.As(err, &apiErr) || apiErr.code != wirecodec.ClientNameTakenCode {
		return false
	}
	if OnClientRefusal != nil {
		OnClientRefusal(r.node.Id, email, apiErr.msg)
	}
	return true
}

// MirroredClients lists those on a node inbound that this panel only saw there.
var MirroredClients func(nodeID, inboundID int) []string

// mirroredFor is empty for a node that does not tell its panels apart. The
// protobuf push has no field for it, so a push that carries one goes as a form.
func (r *Remote) mirroredFor(ib *model.Inbound) []string {
	r.mu.RLock()
	tracks := slices.Contains(r.nodeCaps, wirecodec.CapPanelClients)
	r.mu.RUnlock()
	switch {
	case !tracks:
		return nil
	case ib.MirroredClients != nil || MirroredClients == nil:
		return ib.MirroredClients
	}
	return MirroredClients(r.node.Id, ib.Id)
}

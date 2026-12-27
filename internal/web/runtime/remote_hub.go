package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
)

// IsHubDisconnected reports a hub's refusal of a link it, or the panel, has cut.
func IsHubDisconnected(err error) bool {
	var httpErr *remoteHTTPError
	return errors.As(err, &httpErr) && httpErr.apiCode == wirecodec.HubDisconnectedCode
}

// HubLeave asks the hub to remove this panel's clients and close the link.
func (r *Remote) HubLeave(ctx context.Context) error {
	_, err := r.do(ctx, http.MethodPost, "panel/api/hub/leave", nil)
	if IsHubDisconnected(err) {
		return nil
	}
	return err
}

// HubJoin reopens a link this panel left.
func (r *Remote) HubJoin(ctx context.Context) error {
	_, err := r.do(ctx, http.MethodPost, "panel/api/hub/join", nil)
	return err
}

// HubRefused lists the clients of this panel the hub would not take.
func (r *Remote) HubRefused(ctx context.Context) ([]model.HubLinkConflict, error) {
	env, err := r.do(ctx, http.MethodGet, "panel/api/hub/refusals", nil)
	if err != nil {
		return nil, err
	}
	var rows []model.HubLinkConflict
	if err := json.Unmarshal(env.Obj, &rows); err != nil {
		return nil, fmt.Errorf("decode refused clients: %w", err)
	}
	return rows, nil
}

// HubClearRefused makes the hub decide these clients again on the next push.
func (r *Remote) HubClearRefused(ctx context.Context, emails []string) error {
	_, err := r.do(ctx, http.MethodPost, "panel/api/hub/refusals/clear", map[string]any{"emails": emails})
	return err
}

// hubSnapshot adds what only a hub reports: the link's epoch and refused clients.
func (r *Remote) hubSnapshot(ctx context.Context, list *envelope, snap *TrafficSnapshot) error {
	if !slices.Contains(list.caps, wirecodec.CapHubLink) {
		return nil
	}
	snap.HubEpoch, snap.HubLinkName = list.hubEpoch, list.hubLinkName
	var err error
	snap.HubRefused, err = r.HubRefused(ctx)
	return err
}

// OnHubRefusal records a client the hub turned down while it was being pushed.
var OnHubRefusal func(nodeID int, email, reason string)

// hubRefused reports and absorbs a refusal: resending the same client cannot succeed.
func (r *Remote) hubRefused(email string, err error) bool {
	var apiErr *remoteAPIError
	if !errors.As(err, &apiErr) || apiErr.code != wirecodec.HubNameTakenCode {
		return false
	}
	if OnHubRefusal != nil {
		OnHubRefusal(r.node.Id, email, apiErr.msg)
	}
	return true
}

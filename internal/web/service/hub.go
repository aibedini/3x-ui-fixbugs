package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/util/crypto"
	"github.com/mhsanaei/3x-ui/v3/internal/util/random"

	"gorm.io/gorm"
)

const (
	hubCodePrefix   = "3xhub1."
	hubNameMaxRunes = 64
	// hubSeenEvery throttles the last-seen write of a chatty link.
	hubSeenEvery = 30 * time.Second
)

// ErrHubCodeInUse refuses a second panel presenting an already bound code.
var ErrHubCodeInUse = errors.New("this code is already used by another panel")

// HubService manages the panels connected to this one and applies their writes.
type HubService struct {
	clientService ClientService
}

// HubLinkView is one connected panel as the hub admin sees it.
type HubLinkView struct {
	Id            int    `json:"id" example:"1"`
	Name          string `json:"name" example:"office-panel"`
	State         string `json:"state" example:"active"`
	Waiting       bool   `json:"waiting" example:"false"`
	LastSeenAt    int64  `json:"lastSeenAt" example:"1767225600000"`
	CreatedAt     int64  `json:"createdAt" example:"1767225600000"`
	ClientCount   int    `json:"clientCount" example:"128"`
	OnlineCount   int    `json:"onlineCount" example:"12"`
	ConflictCount int    `json:"conflictCount" example:"0"`
	Usage         int64  `json:"usage" example:"1073741824"`
}

// HubLinkCode carries the connection code, which is shown only once.
type HubLinkCode struct {
	Id   int    `json:"id" example:"1"`
	Name string `json:"name" example:"office-panel"`
	Code string `json:"code" example:"3xhub1.eyJ1cmwiOiJodHRwczovL2h1Yi5leGFtcGxlIiwidG9rZW4iOiJ0In0"`
}

// HubCode is what a connection code holds.
type HubCode struct {
	URL   string `json:"url" example:"https://hub.example.com:2053/panel/"`
	Token string `json:"token" example:"token"`
}

func parseHubURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, common.NewError("enter the panel address as http(s)://host:port/path")
	}
	u.RawQuery, u.Fragment = "", ""
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return u, nil
}

// EncodeHubCode packs the hub's address and token into one pasteable string.
func EncodeHubCode(panelURL, token string) (string, error) {
	u, err := parseHubURL(panelURL)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(HubCode{URL: u.String(), Token: token})
	return hubCodePrefix + base64.RawURLEncoding.EncodeToString(raw), err
}

// DecodeHubCode reads a pasted connection code.
func DecodeHubCode(code string) (HubCode, error) {
	invalid := common.NewError("this is not a connection code")
	body, ok := strings.CutPrefix(strings.TrimSpace(code), hubCodePrefix)
	if !ok {
		return HubCode{}, invalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(body, "="))
	var out HubCode
	if err != nil || json.Unmarshal(raw, &out) != nil || out.Token == "" {
		return HubCode{}, invalid
	}
	u, err := parseHubURL(out.URL)
	if err != nil {
		return HubCode{}, invalid
	}
	out.URL = u.String()
	return out, nil
}

func (s *HubService) link(tx *gorm.DB, id int) (*model.HubLink, error) {
	var link model.HubLink
	if err := tx.First(&link, id).Error; err != nil {
		return nil, err
	}
	return &link, nil
}

func checkHubName(tx *gorm.DB, name string, id int) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > hubNameMaxRunes {
		return "", common.NewError("enter a name of up to 64 characters")
	}
	var count int64
	if err := tx.Model(&model.HubLink{}).Where("LOWER(name) = ? AND id <> ?", strings.ToLower(name), id).Count(&count).Error; err != nil {
		return "", err
	}
	if count > 0 {
		return "", common.NewError("a connected panel with that name already exists")
	}
	return name, nil
}

// newHubToken mints the link's node-sync token and returns its row id and plaintext.
func newHubToken(tx *gorm.DB) (int, string, error) {
	plaintext := random.Seq(48)
	row := &model.ApiToken{
		Name: "hub-link-" + random.Seq(12), Token: crypto.HashTokenSHA256(plaintext),
		Enabled: true, Scope: model.ApiScopeNodeSync,
	}
	err := tx.Create(row).Error
	return row.Id, plaintext, err
}

// AddLink creates a connected-panel entry and its one-time connection code.
func (s *HubService) AddLink(name, panelURL string) (*HubLinkCode, error) {
	var out *HubLinkCode
	err := database.GetDB().Transaction(func(tx *gorm.DB) error {
		name, err := checkHubName(tx, name, 0)
		if err != nil {
			return err
		}
		tokenID, token, err := newHubToken(tx)
		if err != nil {
			return err
		}
		code, err := EncodeHubCode(panelURL, token)
		if err != nil {
			return err
		}
		link := &model.HubLink{Name: name, TokenId: tokenID, State: model.HubLinkActive, Epoch: 1}
		if err := tx.Create(link).Error; err != nil {
			return err
		}
		out = &HubLinkCode{Id: link.Id, Name: link.Name, Code: code}
		return nil
	})
	return out, err
}

// NewCode replaces the link's token and lets a different panel claim it.
func (s *HubService) NewCode(id int, panelURL string) (*HubLinkCode, error) {
	var out *HubLinkCode
	err := database.GetDB().Transaction(func(tx *gorm.DB) error {
		link, err := s.link(tx, id)
		if err != nil {
			return err
		}
		tokenID, token, err := newHubToken(tx)
		if err != nil {
			return err
		}
		code, err := EncodeHubCode(panelURL, token)
		if err != nil {
			return err
		}
		if err := tx.Delete(&model.ApiToken{}, link.TokenId).Error; err != nil {
			return err
		}
		out = &HubLinkCode{Id: link.Id, Name: link.Name, Code: code}
		return tx.Model(link).Updates(map[string]any{"token_id": tokenID, "panel_guid": "", "last_seen_at": 0}).Error
	})
	return out, err
}

// RenameLink changes only the label.
func (s *HubService) RenameLink(id int, name string) error {
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		link, err := s.link(tx, id)
		if err != nil {
			return err
		}
		name, err := checkHubName(tx, name, id)
		if err != nil {
			return err
		}
		return tx.Model(link).Update("name", name).Error
	})
}

// LinkByToken returns the link a token belongs to, or nil for an ordinary token.
func (s *HubService) LinkByToken(tokenID int) (*model.HubLink, error) {
	var links []model.HubLink
	if err := database.GetDB().Where("token_id = ?", tokenID).Limit(1).Find(&links).Error; err != nil || len(links) == 0 {
		return nil, err
	}
	return &links[0], nil
}

// Seen binds the link to the first panel that uses it and records the visit.
func (s *HubService) Seen(link *model.HubLink, guid string) error {
	guid = strings.TrimSpace(guid)
	if guid != "" && link.PanelGuid != guid {
		bound := database.GetDB().Model(&model.HubLink{}).Where("id = ? AND panel_guid IN ?", link.Id, []string{"", guid}).
			Update("panel_guid", guid)
		if bound.Error != nil {
			return bound.Error
		}
		if bound.RowsAffected == 0 {
			return ErrHubCodeInUse
		}
		link.PanelGuid = guid
	}
	now := time.Now()
	if now.UnixMilli()-link.LastSeenAt < hubSeenEvery.Milliseconds() {
		return nil
	}
	link.LastSeenAt = now.UnixMilli()
	return database.GetDB().Model(&model.HubLink{}).Where("id = ?", link.Id).Update("last_seen_at", link.LastSeenAt).Error
}

// Disconnect cuts a link off and removes the clients only it put here.
func (s *HubService) Disconnect(ctx context.Context, id int) (int, bool, error) {
	return s.deactivate(ctx, id, model.HubLinkDisconnected)
}

// Leave is the linked panel disconnecting itself.
func (s *HubService) Leave(ctx context.Context, id int) (int, bool, error) {
	return s.deactivate(ctx, id, model.HubLinkLeft)
}

func (s *HubService) deactivate(ctx context.Context, id int, state string) (int, bool, error) {
	// The state commits first, so a push still in flight is refused by its own transaction.
	err := runSerializedTx(func(tx *gorm.DB) error {
		link, err := s.link(tx, id)
		if err != nil {
			return err
		}
		// The hub admin's cut outranks the panel's own leave.
		if state == model.HubLinkLeft && link.State == model.HubLinkDisconnected {
			return nil
		}
		return tx.Model(link).Update("state", state).Error
	})
	if err != nil {
		return 0, false, err
	}
	return s.evict(ctx, id)
}

// Connect lets a disconnected link back in under a new epoch.
func (s *HubService) Connect(id int) error {
	return s.reactivate(id, model.HubLinkDisconnected, model.HubLinkLeft)
}

// Join undoes the linked panel's own leave; a cut made by the hub admin stands.
func (s *HubService) Join(id int) error {
	link, err := s.link(database.GetDB(), id)
	if err != nil {
		return err
	}
	if link.State == model.HubLinkDisconnected {
		return ErrHubLinkInactive
	}
	return s.reactivate(id, model.HubLinkLeft)
}

func (s *HubService) reactivate(id int, from ...string) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		return tx.Model(&model.HubLink{}).Where("id = ? AND state IN ?", id, from).
			Updates(map[string]any{"state": model.HubLinkActive, "epoch": gorm.Expr("epoch + 1")}).Error
	})
}

// DeleteLink disconnects the link, then forgets it and its token.
func (s *HubService) DeleteLink(ctx context.Context, id int) (bool, error) {
	_, needRestart, err := s.Disconnect(ctx, id)
	if err != nil {
		return needRestart, err
	}
	return needRestart, runSerializedTx(func(tx *gorm.DB) error {
		link, err := s.link(tx, id)
		if err != nil {
			return err
		}
		for _, row := range []any{&model.HubLinkClient{}, &model.HubLinkConflict{}} {
			if err := tx.Where("link_id = ?", id).Delete(row).Error; err != nil {
				return err
			}
		}
		if err := tx.Delete(&model.ApiToken{}, link.TokenId).Error; err != nil {
			return err
		}
		return tx.Delete(link).Error
	})
}

// ReapDetached finishes cleanups that a restart or an error left half done.
func (s *HubService) ReapDetached(ctx context.Context) (bool, error) {
	var ids []int
	if err := database.GetDB().Model(&model.HubLink{}).
		Where("state <> ? AND id IN (SELECT link_id FROM hub_link_clients)", model.HubLinkActive).
		Pluck("id", &ids).Error; err != nil {
		return false, err
	}
	var needRestart bool
	var errs []error
	for _, id := range ids {
		_, restart, err := s.evict(ctx, id)
		needRestart = needRestart || restart
		errs = append(errs, err)
	}
	return needRestart, errors.Join(errs...)
}

// Conflicts lists the names the hub refused from a link.
func (s *HubService) Conflicts(id int) ([]model.HubLinkConflict, error) {
	rows := []model.HubLinkConflict{}
	err := database.GetDB().Where("link_id = ?", id).Order("email").Find(&rows).Error
	return rows, err
}

// ClearRefused forgets refused names so the link's next push decides them again.
func (s *HubService) ClearRefused(linkID int, emails []string) error {
	for _, batch := range chunkStrings(emails, sqlInChunk) {
		keys := make([]string, len(batch))
		for i, email := range batch {
			keys[i] = hubKey(email)
		}
		if err := database.GetDB().Where("link_id = ? AND email IN ?", linkID, keys).Delete(&model.HubLinkConflict{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// Links lists the connected panels with what each one has here.
func (s *HubService) Links() ([]HubLinkView, error) {
	db := database.GetDB()
	var links []model.HubLink
	if err := db.Order("id").Find(&links).Error; err != nil {
		return nil, err
	}
	var claims []struct {
		LinkId int
		Email  string
		Usage  int64
	}
	if err := db.Raw(`SELECT claim.link_id AS link_id, client.email AS email,
			COALESCE(MAX(stats.up + stats.down), 0) AS usage
		FROM hub_link_clients AS claim
		JOIN clients AS client ON client.id = claim.client_id
		LEFT JOIN client_traffics AS stats ON stats.email = client.email
		GROUP BY claim.link_id, client.email`).Scan(&claims).Error; err != nil {
		return nil, err
	}
	var conflicts []struct {
		LinkId int
		Total  int
	}
	if err := db.Model(&model.HubLinkConflict{}).Select("link_id, COUNT(*) AS total").Group("link_id").Scan(&conflicts).Error; err != nil {
		return nil, err
	}
	online := map[string]bool{}
	for _, email := range (&InboundService{}).GetOnlineClients() {
		online[email] = true
	}
	out := make([]HubLinkView, len(links))
	index := make(map[int]*HubLinkView, len(links))
	for i, link := range links {
		out[i] = HubLinkView{
			Id: link.Id, Name: link.Name, State: link.State, Waiting: link.LastSeenAt == 0,
			LastSeenAt: link.LastSeenAt, CreatedAt: link.CreatedAt,
		}
		index[link.Id] = &out[i]
	}
	for _, claim := range claims {
		view := index[claim.LinkId]
		if view == nil {
			continue
		}
		view.ClientCount++
		view.Usage += claim.Usage
		if online[claim.Email] {
			view.OnlineCount++
		}
	}
	for _, conflict := range conflicts {
		if view := index[conflict.LinkId]; view != nil {
			view.ConflictCount = conflict.Total
		}
	}
	return out, nil
}

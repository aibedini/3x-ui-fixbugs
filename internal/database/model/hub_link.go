package model

// Hub link states. Disconnected is the hub admin's cut; left is the linked panel's own.
const (
	HubLinkActive       = "active"
	HubLinkDisconnected = "disconnected"
	HubLinkLeft         = "left"
)

// HubLink is one panel connected to this server with its own node-sync token.
type HubLink struct {
	Id      int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name    string `json:"name" gorm:"uniqueIndex;not null" example:"office-panel"`
	TokenId int    `json:"-" gorm:"index"`
	State   string `json:"state" gorm:"not null" example:"active"`
	// Epoch rises on every reactivation, telling the linked panel to push its roster again.
	Epoch        int    `json:"epoch" gorm:"not null" example:"1"`
	PanelGuid    string `json:"-"`
	PanelVersion string `json:"panelVersion" example:"v3.0.0"`
	LastSeenAt   int64  `json:"lastSeenAt" example:"1767225600000"`
	CreatedAt    int64  `json:"createdAt" gorm:"autoCreateTime:milli" example:"1767225600000"`
}

// HubLinkClient records that a link put this client on this inbound.
type HubLinkClient struct {
	LinkId    int `gorm:"primaryKey;autoIncrement:false"`
	InboundId int `gorm:"primaryKey;autoIncrement:false;index:idx_hub_link_clients_member,priority:1"`
	ClientId  int `gorm:"primaryKey;autoIncrement:false;index:idx_hub_link_clients_member,priority:2"`
}

// HubLinkConflict is a client the hub refused because its name belongs to someone else.
type HubLinkConflict struct {
	LinkId int    `json:"-" gorm:"primaryKey;autoIncrement:false"`
	Email  string `json:"email" gorm:"primaryKey" example:"alice"`
	// Protocol and Credential (a digest) let the sender tell a changed client apart.
	Protocol   string `json:"protocol" example:"vless"`
	Credential string `json:"credential" example:"9f86d081884c7d65"`
	SeenAt     int64  `json:"seenAt" example:"1767225600000"`
}

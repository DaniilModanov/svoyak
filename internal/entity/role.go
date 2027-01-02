package entity

// Role — роль участника комнаты.
type Role string

// Роли участников.
const (
	RoleShowman Role = "showman"
	RolePlayer  Role = "player"
	RoleViewer  Role = "viewer"
)

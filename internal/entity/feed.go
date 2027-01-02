package entity

// FeedEntry — запись в ленте комнаты.
type FeedEntry struct {
	Kind   string `json:"kind"` // system | chat
	Author string `json:"author,omitempty"`
	Text   string `json:"text"`
	Time   int64  `json:"time"`
}

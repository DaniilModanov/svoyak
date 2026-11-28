// Package siq parses SIGame question packages (.siq, format version 5).
//
// A .siq file is a zip archive containing content.xml plus media folders
// (Images/, Audio/, Video/, Html/). Media entry names inside the archive are
// URL-escaped, while content.xml references them by their plain names.
package siq

import (
	"fmt"
	"strings"
	"time"
)

// Package is the root <package> element.
type Package struct {
	Name        string   `xml:"name,attr" json:"name"`
	Version     string   `xml:"version,attr" json:"version"`
	ID          string   `xml:"id,attr" json:"id"`
	Date        string   `xml:"date,attr" json:"date,omitempty"`
	Difficulty  int      `xml:"difficulty,attr" json:"difficulty,omitempty"`
	Logo        string   `xml:"logo,attr" json:"logo,omitempty"` // "@file.jpg" → Images/file.jpg
	Language    string   `xml:"language,attr" json:"language,omitempty"`
	Publisher   string   `xml:"publisher,attr" json:"publisher,omitempty"`
	Restriction string   `xml:"restriction,attr" json:"restriction,omitempty"`
	Tags        []string `xml:"tags>tag" json:"tags,omitempty"`
	Files       []File   `xml:"files>file" json:"files,omitempty"`
	Info        Info     `xml:"info" json:"info"`
	Rounds      []Round  `xml:"rounds>round" json:"rounds"`
}

// File is a declared media file with its SHA-256 hash.
type File struct {
	Name string `xml:"name,attr" json:"name"`
	Hash string `xml:"hash,attr" json:"hash"`
}

// Info is shared metadata on package/round/theme/question.
type Info struct {
	Authors  []string `xml:"authors>author" json:"authors,omitempty"`
	Sources  []string `xml:"sources>source" json:"sources,omitempty"`
	Comments string   `xml:"comments" json:"comments,omitempty"`
}

// Round types. SIGame spells the standard round "standart"; the correct
// English "standard" is accepted too, and an empty type means standard.
const (
	RoundStandard        = "standart"
	RoundStandardEnglish = "standard"
	RoundFinal           = "final"
)

type Round struct {
	Name   string  `xml:"name,attr" json:"name"`
	Type   string  `xml:"type,attr" json:"type,omitempty"` // "" == standard
	Info   Info    `xml:"info" json:"info"`
	Themes []Theme `xml:"themes>theme" json:"themes"`
}

func (r Round) IsFinal() bool { return r.Type == RoundFinal }

type Theme struct {
	Name      string     `xml:"name,attr" json:"name"`
	Info      Info       `xml:"info" json:"info"`
	Questions []Question `xml:"questions>question" json:"questions"`
}

// Question types (attribute "type"; empty means a simple question).
const (
	QSimple            = "simple"
	QSecret            = "secret"            // "кот в мешке"
	QSecretPublicPrice = "secretPublicPrice" // кот в мешке с открытой ценой
	QSecretNoQuestion  = "secretNoQuestion"
	QStake             = "stake" // аукцион
	QStakeAll          = "stakeAll"
	QNoRisk            = "noRisk"
	QForAll            = "forAll"
	QForYourself       = "forYourself"
)

type Question struct {
	Price  int      `xml:"price,attr" json:"price"`
	Type   string   `xml:"type,attr" json:"type,omitempty"`
	Info   Info     `xml:"info" json:"info"`
	Params []Param  `xml:"params>param" json:"params"`
	Right  []string `xml:"right>answer" json:"right"`
	Wrong  []string `xml:"wrong>answer" json:"wrong,omitempty"`
}

// Kind returns the question type, defaulting to "simple".
func (q Question) Kind() string {
	if q.Type == "" {
		return QSimple
	}
	return q.Type
}

// Param returns the parameter with the given name, or nil.
func (q Question) Param(name string) *Param {
	for i := range q.Params {
		if q.Params[i].Name == name {
			return &q.Params[i]
		}
	}
	return nil
}

// Body is the "question" content (what is shown to players).
func (q Question) Body() []Item {
	if p := q.Param("question"); p != nil {
		return p.Items
	}
	return nil
}

// AnswerContent is the optional "answer" content shown after the answer.
func (q Question) AnswerContent() []Item {
	if p := q.Param("answer"); p != nil {
		return p.Items
	}
	return nil
}

// Param is <param>. Depending on Type it carries content items, a number set
// or a plain text value (e.g. selectionMode).
type Param struct {
	Name      string     `xml:"name,attr" json:"name"`
	Type      string     `xml:"type,attr" json:"type,omitempty"` // content | numberSet | group | "" (simple)
	Items     []Item     `xml:"item" json:"items,omitempty"`
	NumberSet *NumberSet `xml:"numberSet" json:"numberSet,omitempty"`
	Value     string     `xml:",chardata" json:"value,omitempty"`
}

type NumberSet struct {
	Minimum int `xml:"minimum,attr" json:"minimum"`
	Maximum int `xml:"maximum,attr" json:"maximum"`
	Step    int `xml:"step,attr" json:"step"`
}

// normalize swaps an inverted range and drops a negative step.
func (ns *NumberSet) normalize() {
	if ns.Minimum > ns.Maximum {
		ns.Minimum, ns.Maximum = ns.Maximum, ns.Minimum
	}
	if ns.Step < 0 {
		ns.Step = 0
	}
}

// Item content types.
const (
	ItemText  = "text"
	ItemImage = "image"
	ItemAudio = "audio"
	ItemVideo = "video"
	ItemHTML  = "html"
)

// Item is a single piece of question/answer content.
type Item struct {
	Type          string `xml:"type,attr" json:"type,omitempty"` // "" == text
	IsRef         bool   `xml:"isRef,attr" json:"isRef,omitempty"`
	Placement     string `xml:"placement,attr" json:"placement,omitempty"` // screen | replic | background
	Duration      string `xml:"duration,attr" json:"duration,omitempty"`   // hh:mm:ss
	WaitForFinish *bool  `xml:"waitForFinish,attr" json:"waitForFinish,omitempty"`
	Value         string `xml:",chardata" json:"value"`
}

func (it Item) Kind() string {
	if it.Type == "" {
		return ItemText
	}
	return it.Type
}

// Dur parses the duration attribute (0 if absent/invalid).
func (it Item) Dur() time.Duration {
	var h, m, s int
	if _, err := fmt.Sscanf(it.Duration, "%d:%d:%d", &h, &m, &s); err != nil {
		return 0
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second
}

// MediaFolder returns the archive folder for a media item type.
func MediaFolder(kind string) string {
	switch kind {
	case ItemImage:
		return "Images"
	case ItemAudio:
		return "Audio"
	case ItemVideo:
		return "Video"
	case ItemHTML:
		return "Html"
	}
	return ""
}

// MediaPath is the logical archive path of a referenced item, e.g. "Images/a.png".
func (it Item) MediaPath() string {
	if !it.IsRef {
		return ""
	}
	return MediaFolder(it.Kind()) + "/" + strings.TrimSpace(it.Value)
}

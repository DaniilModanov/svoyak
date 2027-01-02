// Package entity holds the data the game is about. It knows nothing of files,
// HTTP or the live room and imports no other package of the project.
package entity

import (
	"fmt"
	"strings"
	"time"
)

// Package is the root <package> element.
type Package struct {
	Name        string   `json:"name"                  xml:"name,attr"`
	Version     string   `json:"version"               xml:"version,attr"`
	ID          string   `json:"id"                    xml:"id,attr"`
	Date        string   `json:"date,omitempty"        xml:"date,attr"`
	Difficulty  int      `json:"difficulty,omitempty"  xml:"difficulty,attr"`
	Logo        string   `json:"logo,omitempty"        xml:"logo,attr"` // "@file.jpg" → Images/file.jpg
	Language    string   `json:"language,omitempty"    xml:"language,attr"`
	Publisher   string   `json:"publisher,omitempty"   xml:"publisher,attr"`
	Restriction string   `json:"restriction,omitempty" xml:"restriction,attr"`
	Tags        []string `json:"tags,omitempty"        xml:"tags>tag"`
	Files       []File   `json:"files,omitempty"       xml:"files>file"`
	Info        Info     `json:"info"                  xml:"info"`
	Rounds      []Round  `json:"rounds"                xml:"rounds>round"`
}

// Normalize repairs malformed values that would otherwise break the game.
func (p *Package) Normalize() {
	for ri := range p.Rounds {
		for ti := range p.Rounds[ri].Themes {
			for qi := range p.Rounds[ri].Themes[ti].Questions {
				q := &p.Rounds[ri].Themes[ti].Questions[qi]
				for pi := range q.Params {
					if ns := q.Params[pi].NumberSet; ns != nil {
						ns.normalize()
					}
				}
			}
		}
	}
}

// LogoPath returns the archive path of the package logo ("" if none).
func (p *Package) LogoPath() string {
	if !strings.HasPrefix(p.Logo, "@") {
		return ""
	}
	return "Images/" + p.Logo[1:]
}

// Walk visits every content item (question and answer params) in the package.
func (p *Package) Walk(fn func(r *Round, t *Theme, q *Question, it *Item)) {
	for ri := range p.Rounds {
		r := &p.Rounds[ri]
		for ti := range r.Themes {
			t := &r.Themes[ti]
			for qi := range t.Questions {
				q := &t.Questions[qi]
				for pi := range q.Params {
					for ii := range q.Params[pi].Items {
						fn(r, t, q, &q.Params[pi].Items[ii])
					}
				}
			}
		}
	}
}

// File is a declared media file with its SHA-256 hash.
type File struct {
	Name string `json:"name" xml:"name,attr"`
	Hash string `json:"hash" xml:"hash,attr"`
}

// Info is shared metadata on package/round/theme/question.
type Info struct {
	Authors  []string `json:"authors,omitempty"  xml:"authors>author"`
	Sources  []string `json:"sources,omitempty"  xml:"sources>source"`
	Comments string   `json:"comments,omitempty" xml:"comments"`
}

// Round types. SIGame spells the standard round "standart"; the correct
// English "standard" is accepted too, and an empty type means standard.
const (
	RoundStandard        = "standart"
	RoundStandardEnglish = "standard"
	RoundFinal           = "final"
)

// Round is a <round>: themes played one after another.
type Round struct {
	Name   string  `json:"name"           xml:"name,attr"`
	Type   string  `json:"type,omitempty" xml:"type,attr"` // "" == standard
	Info   Info    `json:"info"           xml:"info"`
	Themes []Theme `json:"themes"         xml:"themes>theme"`
}

// IsFinal reports whether this is the final round.
func (r Round) IsFinal() bool { return r.Type == RoundFinal }

// Theme is a <theme>: a row of questions.
type Theme struct {
	Name      string     `json:"name"      xml:"name,attr"`
	Info      Info       `json:"info"      xml:"info"`
	Questions []Question `json:"questions" xml:"questions>question"`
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

// Question is a <question> with its content, right and wrong answers.
type Question struct {
	Price  int      `json:"price"           xml:"price,attr"`
	Type   string   `json:"type,omitempty"  xml:"type,attr"`
	Info   Info     `json:"info"            xml:"info"`
	Params []Param  `json:"params"          xml:"params>param"`
	Right  []string `json:"right"           xml:"right>answer"`
	Wrong  []string `json:"wrong,omitempty" xml:"wrong>answer"`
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
	Name      string     `json:"name"                xml:"name,attr"`
	Type      string     `json:"type,omitempty"      xml:"type,attr"` // content | numberSet | group | "" (simple)
	Items     []Item     `json:"items,omitempty"     xml:"item"`
	NumberSet *NumberSet `json:"numberSet,omitempty" xml:"numberSet"`
	Value     string     `json:"value,omitempty"     xml:",chardata"`
}

// NumberSet is a range of prices to choose from.
type NumberSet struct {
	Minimum int `json:"minimum" xml:"minimum,attr"`
	Maximum int `json:"maximum" xml:"maximum,attr"`
	Step    int `json:"step"    xml:"step,attr"`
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
	Type          string `json:"type,omitempty"          xml:"type,attr"` // "" == text
	IsRef         bool   `json:"isRef,omitempty"         xml:"isRef,attr"`
	Placement     string `json:"placement,omitempty"     xml:"placement,attr"` // screen | replic | background
	Duration      string `json:"duration,omitempty"      xml:"duration,attr"`  // hh:mm:ss
	WaitForFinish *bool  `json:"waitForFinish,omitempty" xml:"waitForFinish,attr"`
	Value         string `json:"value"                   xml:",chardata"`
}

// Kind returns the content type, defaulting to text.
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

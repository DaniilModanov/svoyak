package entity

import (
	"errors"
	"fmt"
	"time"
)

var (
	errTimerPreset = errors.New("Неизвестный набор таймеров")
	errTimerCustom = errors.New("Укажите свои значения таймеров")
	errTimerRange  = errors.New("Недопустимое время")
)

// Config задаёт тайминги игры.
type Config struct {
	IntroTime      time.Duration `json:"introTime"`      // заставка раунда
	ButtonTime     time.Duration `json:"buttonTime"`     // окно для нажатия кнопки после чтения
	AnswerTime     time.Duration `json:"answerTime"`     // время на устный ответ
	AnswerShowTime time.Duration `json:"answerShowTime"` // показ правильного ответа
	WrittenTime    time.Duration `json:"writtenTime"`    // письменный ответ на «вопрос для всех»
	FinalStakeTime time.Duration `json:"finalStakeTime"` // ставки в финале
	FinalTime      time.Duration `json:"finalTime"`      // письменный ответ в финале
	FalseStart     time.Duration `json:"falseStart"`     // блокировка кнопки за фальстарт
	// OfflineTimeout — сколько ждать отключившегося, прежде чем освободить его место.
	// Это настройка сервера, а не комнаты, поэтому с комнатой она не сохраняется.
	OfflineTimeout time.Duration `json:"-"`
	ManualAnswer   bool          `json:"manualAnswer"` // время на устный ответ показывается, но решает ведущий
}

// DefaultConfig — тайминги по умолчанию.
func DefaultConfig() Config {
	return Config{
		IntroTime:      4 * time.Second,
		ButtonTime:     5 * time.Second,
		AnswerTime:     20 * time.Second,
		AnswerShowTime: 5 * time.Second,
		WrittenTime:    30 * time.Second,
		FinalStakeTime: 30 * time.Second,
		FinalTime:      45 * time.Second,
		FalseStart:     time.Second,
		OfflineTimeout: 5 * time.Minute,
	}
}

// TimerPreset — набор таймеров комнаты.
type TimerPreset string

// Наборы таймеров.
const (
	TimersFast   TimerPreset = "fast"
	TimersNormal TimerPreset = "normal"
	TimersSlow   TimerPreset = "slow"
	TimersCustom TimerPreset = "custom"
)

// TimerSettings — таймеры, выбранные при создании комнаты.
type TimerSettings struct {
	Preset       TimerPreset  `json:"preset"`
	Custom       *TimerValues `json:"custom,omitempty"` // только для TimersCustom
	ManualAnswer bool         `json:"manualAnswer"`     // время на устный ответ вышло — решает ведущий
}

// TimerValues — длительности в секундах.
type TimerValues struct {
	Button     int `json:"button"`     // нажать кнопку после чтения
	Answer     int `json:"answer"`     // устный ответ
	AnswerShow int `json:"answerShow"` // показ правильного ответа
	Written    int `json:"written"`    // письменный ответ, кроме времени на чтение
	FinalStake int `json:"finalStake"` // ставка в финале
	Final      int `json:"final"`      // ответ в финале, кроме времени на чтение
}

// TimerOptions — готовые наборы таймеров и границы своих значений.
type TimerOptions struct {
	Presets []TimerPresetView `json:"presets"`
	Min     TimerValues       `json:"min"`
	Max     TimerValues       `json:"max"`
}

// TimerPresetView — готовый набор таймеров.
type TimerPresetView struct {
	Preset TimerPreset `json:"preset"`
	Values TimerValues `json:"values"`
}

// timerField связывает одну настройку с её значением в Config. Числа — секунды.
type timerField struct {
	label      string
	value      func(*TimerValues) *int
	time       func(*Config) *time.Duration
	fast, slow int
	low, high  int
}

func timerFields() []timerField {
	return []timerField{
		{
			label: "время на кнопку", fast: 3, slow: 8, low: 2, high: 60,
			value: func(v *TimerValues) *int { return &v.Button },
			time:  func(c *Config) *time.Duration { return &c.ButtonTime },
		},
		{
			label: "устный ответ", fast: 12, slow: 35, low: 5, high: 300,
			value: func(v *TimerValues) *int { return &v.Answer },
			time:  func(c *Config) *time.Duration { return &c.AnswerTime },
		},
		{
			label: "показ правильного ответа", fast: 4, slow: 8, low: 2, high: 60,
			value: func(v *TimerValues) *int { return &v.AnswerShow },
			time:  func(c *Config) *time.Duration { return &c.AnswerShowTime },
		},
		{
			label: "письменный ответ", fast: 20, slow: 60, low: 10, high: 600,
			value: func(v *TimerValues) *int { return &v.Written },
			time:  func(c *Config) *time.Duration { return &c.WrittenTime },
		},
		{
			label: "ставка в финале", fast: 20, slow: 45, low: 10, high: 300,
			value: func(v *TimerValues) *int { return &v.FinalStake },
			time:  func(c *Config) *time.Duration { return &c.FinalStakeTime },
		},
		{
			label: "ответ в финале", fast: 30, slow: 90, low: 10, high: 600,
			value: func(v *TimerValues) *int { return &v.Final },
			time:  func(c *Config) *time.Duration { return &c.FinalTime },
		},
	}
}

// TimerOptions — что предложить при создании комнаты. «Обычно» — сами cfg.
func (cfg Config) TimerOptions() TimerOptions {
	fast := TimerPresetView{Preset: TimersFast}
	normal := TimerPresetView{Preset: TimersNormal}
	slow := TimerPresetView{Preset: TimersSlow}
	var o TimerOptions
	for _, f := range timerFields() {
		*f.value(&fast.Values) = f.fast
		*f.value(&normal.Values) = int(*f.time(&cfg) / time.Second)
		*f.value(&slow.Values) = f.slow
		*f.value(&o.Min) = f.low
		*f.value(&o.Max) = f.high
	}
	o.Presets = []TimerPresetView{fast, normal, slow}
	return o
}

// WithTimers применяет настройки комнаты к таймингам сервера. Без настроек
// тайминги остаются прежними.
func (cfg Config) WithTimers(s *TimerSettings) (Config, error) {
	if s == nil {
		return cfg, nil
	}
	cfg.ManualAnswer = s.ManualAnswer
	if s.Preset == TimersCustom && s.Custom == nil {
		return cfg, errTimerCustom
	}
	for _, f := range timerFields() {
		var seconds int
		switch s.Preset {
		case TimersNormal:
			continue
		case TimersFast:
			seconds = f.fast
		case TimersSlow:
			seconds = f.slow
		case TimersCustom:
			seconds = *f.value(s.Custom)
			if seconds < f.low || seconds > f.high {
				return cfg, fmt.Errorf("%w: %s — от %d до %d с", errTimerRange, f.label, f.low, f.high)
			}
		default:
			return cfg, errTimerPreset
		}
		*f.time(&cfg) = time.Duration(seconds) * time.Second
	}
	return cfg, nil
}

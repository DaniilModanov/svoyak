package entity

import (
	"errors"
	"testing"
	"time"
)

func TestTimerSettings(t *testing.T) {
	t.Parallel()
	def := DefaultConfig()
	for name, s := range map[string]*TimerSettings{"none": nil, "normal": {Preset: TimersNormal}} {
		if got, err := def.WithTimers(s); err != nil || got != def {
			t.Errorf("%s: %+v, %v; want today's timings", name, got, err)
		}
	}

	options := def.TimerOptions()
	for _, p := range options.Presets {
		byName, err := def.WithTimers(&TimerSettings{Preset: p.Preset, ManualAnswer: true})
		if err != nil || !byName.ManualAnswer {
			t.Fatalf("%s: %+v, %v", p.Preset, byName, err)
		}
		byValue, err := def.WithTimers(&TimerSettings{Preset: TimersCustom, Custom: &p.Values, ManualAnswer: true})
		if err != nil || byName != byValue {
			t.Errorf("%s is shown as %+v, but plays as %+v (%v)", p.Preset, p.Values, byName, err)
		}
	}

	want := def
	want.ButtonTime, want.AnswerTime, want.AnswerShowTime = 2*time.Second, 5*time.Second, 2*time.Second
	want.WrittenTime, want.FinalStakeTime, want.FinalTime = 10*time.Second, 10*time.Second, 10*time.Second
	if got, err := def.WithTimers(&TimerSettings{Preset: TimersCustom, Custom: &options.Min}); err != nil || got != want {
		t.Errorf("lowest: %+v, %v", got, err)
	}
	if _, err := def.WithTimers(&TimerSettings{Preset: TimersCustom, Custom: &options.Max}); err != nil {
		t.Errorf("highest: %v", err)
	}
}

func TestTimerSettingsRefused(t *testing.T) {
	t.Parallel()
	def := DefaultConfig()
	options := def.TimerOptions()
	for _, f := range timerFields() {
		for _, seconds := range []int{f.low - 1, f.high + 1, 0, -1, 1 << 62} {
			v := options.Presets[1].Values
			*f.value(&v) = seconds
			_, err := def.WithTimers(&TimerSettings{Preset: TimersCustom, Custom: &v})
			if !errors.Is(err, errTimerRange) {
				t.Errorf("%s = %d: %v", f.label, seconds, err)
			}
		}
	}
	if _, err := def.WithTimers(&TimerSettings{Preset: TimersCustom}); !errors.Is(err, errTimerCustom) {
		t.Errorf("no values: %v", err)
	}
	if _, err := def.WithTimers(&TimerSettings{Preset: "instant"}); !errors.Is(err, errTimerPreset) {
		t.Errorf("unknown preset: %v", err)
	}
}

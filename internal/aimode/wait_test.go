package aimode

import (
	"testing"
	"time"
)

// The wait loop used to end an answer as soon as the text stood still for four
// polls (two seconds) with no stop button visible. Google pauses exactly like
// that before it streams a long code block, and the stop button turned out not
// to be visible in this layout at all, so the pause cut the answer before its
// code. The decision is checked here on its own, without a browser.
func TestAnswerDoneTrustsTheFinishedBlockAndNotAShortPause(t *testing.T) {
	window := 30 * time.Second
	wholeAnswer := "Готово.\n\n```bsl\nФункция А() Экспорт\nКонецФункции\n```"
	cutAnswer := "**Свойства общего модуля**\n\n- **Имя**: `МаппингВнешнихДокументов`"
	cases := []struct {
		name      string
		footer    bool
		snapshot  Snapshot
		answer    string
		stable    int
		unchanged time.Duration
		want      bool
	}{
		{
			name:      "the footer of a ready answer ends the wait at once",
			footer:    true,
			answer:    cutAnswer,
			stable:    0,
			unchanged: 0,
			want:      true,
		},
		{
			name:      "a settled block counts once the text stops moving",
			snapshot:  Snapshot{Settled: true},
			answer:    wholeAnswer,
			stable:    1,
			unchanged: 500 * time.Millisecond,
			want:      true,
		},
		{
			name:      "a block Google marked complete ends the wait",
			snapshot:  Snapshot{Complete: true},
			answer:    wholeAnswer,
			stable:    1,
			unchanged: 500 * time.Millisecond,
			want:      true,
		},
		{
			name:      "a settled block does not end the wait on its first poll",
			snapshot:  Snapshot{Settled: true},
			answer:    wholeAnswer,
			stable:    0,
			unchanged: 0,
			want:      false,
		},
		{
			name:      "the pause before the code block is not the end",
			snapshot:  Snapshot{},
			answer:    cutAnswer,
			stable:    4,
			unchanged: 8 * time.Second,
			want:      false,
		},
		{
			name:      "an answer with an open code block never ends by silence",
			snapshot:  Snapshot{},
			answer:    "Готово.\n\n```bsl\nФункция А() Экспорт\n",
			stable:    40,
			unchanged: window,
			want:      false,
		},
		{
			name:      "a line that plainly continues never ends by silence",
			snapshot:  Snapshot{},
			answer:    "Дальше нужно сделать так:",
			stable:    40,
			unchanged: window,
			want:      false,
		},
		{
			name:      "silence for the whole window ends the wait on a whole-looking answer",
			snapshot:  Snapshot{},
			answer:    wholeAnswer,
			stable:    2,
			unchanged: window,
			want:      true,
		},
		{
			name:      "a running turn never ends by silence",
			snapshot:  Snapshot{Generating: true},
			answer:    wholeAnswer,
			stable:    40,
			unchanged: time.Minute,
			want:      false,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := answerDone(test.footer, test.snapshot, test.answer, test.stable, test.unchanged, window)
			if got != test.want {
				t.Fatalf("answerDone(%+v, stable=%d, unchanged=%s, answer=%q) = %t, want %t",
					test.snapshot, test.stable, test.unchanged, test.answer, got, test.want)
			}
		})
	}
}

// The silence window is measured in tens of seconds: Google keeps quiet for
// many seconds before it streams a long code block.
func TestDefaultSettleWindowIsLong(t *testing.T) {
	config := DefaultConfig()
	if config.SettleWindow < 20*time.Second {
		t.Fatalf("SettleWindow = %s, want at least 20s", config.SettleWindow)
	}
	if config.PollInterval <= 0 {
		t.Fatalf("PollInterval = %s", config.PollInterval)
	}
}

package aimode

import (
	"strings"
	"testing"
)

// The composer keeps the prompt while Google decides whether it may send it, so
// every retry step keys on the field still holding the text.
func TestPromptInInputToleratesWhitespaceAndExtraText(t *testing.T) {
	prompt := "Запрос целиком — в приложении coddy-request.md.\nПрочитай его полностью."
	cases := []struct {
		name  string
		value string
		want  bool
	}{
		{"identical", prompt, true},
		{"collapsed whitespace", "Запрос целиком — в приложении coddy-request.md. Прочитай его полностью.", true},
		{"surrounding whitespace", "  " + prompt + "\n", true},
		{"stale other text", "совсем другой запрос", false},
		{"empty field", "", false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := promptInInput(Snapshot{InputValue: test.value}, prompt)
			if got != test.want {
				t.Fatalf("promptInInput(%q) = %t, want %t", test.value, got, test.want)
			}
		})
	}
	if promptInInput(Snapshot{InputValue: "что-то"}, "") {
		t.Fatal("an empty prompt can never sit in the input")
	}
}

// The error is the only trace of the failure the person sees, so it has to name
// the stuck state: a disabled Send button reads differently from a click that
// never landed.
func TestSubmissionErrorNamesTheStuckComposer(t *testing.T) {
	prompt := "Запрос целиком — в приложении coddy-request.md."
	cases := []struct {
		name    string
		last    Snapshot
		want    []string
		notWant []string
	}{
		{
			name:    "send button stayed disabled with a chip",
			last:    Snapshot{InputValue: prompt, SendFound: true, SendDisabled: true, Chips: 1},
			want:    []string{"did not accept the programmatic submission", "Send button stayed disabled", "attachments: 1", "Inspect the shared tab"},
			notWant: []string{"did not leave the input"},
		},
		{
			name: "no send button at all",
			last: Snapshot{InputValue: prompt},
			want: []string{"did not leave the input", "no send button"},
		},
		{
			name: "click accepted but the turn never started",
			last: Snapshot{InputValue: "", SendFound: true},
			want: []string{"left the input, but no AI Mode turn started"},
		},
		{
			name: "upload still running",
			last: Snapshot{InputValue: prompt, SendFound: true, SendDisabled: true, Chips: 2, Uploading: true},
			want: []string{"attachments: 2", "upload is still running"},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := submissionError(test.last, prompt)
			if err == nil {
				t.Fatal("submissionError returned nil")
			}
			message := err.Error()
			for _, want := range test.want {
				if !strings.Contains(message, want) {
					t.Fatalf("error %q is missing %q", message, want)
				}
			}
			for _, notWant := range test.notWant {
				if strings.Contains(message, notWant) {
					t.Fatalf("error %q still says %q", message, notWant)
				}
			}
		})
	}
}

// An accepted turn is not a submission failure: the empty field is what the
// provider treats as "the query left the composer".
func TestAcceptedRequiresTheFieldToClear(t *testing.T) {
	browser := &Browser{config: DefaultConfig()}
	before := Snapshot{URL: "https://www.google.com/search?udm=50", InputValue: ""}
	if browser.accepted(Snapshot{URL: before.URL, InputValue: "запрос"}, before, "", "запрос") {
		t.Fatal("a composer that still holds the query is not accepted")
	}
	if !browser.accepted(Snapshot{URL: before.URL, InputValue: ""}, before, "", "запрос") {
		t.Fatal("an empty composer after typing is an accepted submission")
	}
}

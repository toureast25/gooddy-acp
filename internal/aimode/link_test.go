package aimode

import "testing"

// Only an address with a thread token reopens the dialogue. A plain search URL
// is what the provider used to hand to the chat, and it always started a new
// conversation.
func TestIsThreadURL(t *testing.T) {
	thread := []string{
		"https://www.google.com/search?aep=11&udm=50&q=Reply+with+OK&mtid=C0Aja7HaLIPBwPAPoNixoQM&mstk=AUtExfCcnx2&csuir=1",
		"https://www.google.com/search?q=hello&vsrid=abc123&udm=50",
		"https://www.google.com/search?q=hello&gsessionid=xyz",
		"https://www.google.com/search?mstk=token",
	}
	for _, value := range thread {
		if !IsThreadURL(value) {
			t.Fatalf("IsThreadURL(%q) = false, want true", value)
		}
	}

	search := []string{
		"https://www.google.com/search?newwindow=1&sca_esv=9f3a&aep=11&prmd=ivns&source=lnms&sa=X&q=Reply%20with%20OK",
		"https://www.google.com/search?q=hello&udm=50",
		"https://www.google.com/search?mtid=&q=hello",
		"",
		"   ",
		"not a url",
	}
	for _, value := range search {
		if IsThreadURL(value) {
			t.Fatalf("IsThreadURL(%q) = true, want false", value)
		}
	}
}

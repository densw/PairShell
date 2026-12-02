package uiassets

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestSharedTerminalTabsExposeSelectionAndHumanControls(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		ids          []string
	}{
		{"customer", Control, []string{"customer-terminal-tabs", "customer-terminal"}},
		{"merchant", Merchant, []string{"merchant-terminal-tabs", "terminal-new", "terminal-close", "managed-terminals"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(tc.source))
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range tc.ids {
				if byID(doc, id) == nil {
					t.Errorf("missing terminal tab element %s", id)
				}
			}
		})
	}
}

package controller

import "testing"

func TestBrowserOriginRequiresExplicitValidList(t *testing.T) {
	const wanted = "https://console.example:9443"
	for _, tc := range []struct {
		list    string
		allowed bool
	}{
		{"\n https://other.example \n" + wanted + "/\n", true}, {"https://console.example", false}, {wanted + "\nhttps://*.example", false}, {wanted + "\nhttps://other.example:70000", false}, {wanted + "\nhttps://other.example/nested", false}, {wanted + "\nhttps://user@other.example", false}, {wanted + "\nhttps://other.example?", false},
	} {
		if got := browserOriginAllowed(wanted, tc.list); got != tc.allowed {
			t.Errorf("list %q: got %v", tc.list, got)
		}
	}
}

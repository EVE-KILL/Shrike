package frontend

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eve-kill/shrike/internal/api"
)

func TestAllianceMemberPickerCanReuseOnlyAnIdenticalDirectory(t *testing.T) {
	corps := make([]api.EntityCorporation, 65)
	for i := range corps {
		corps[i] = api.EntityCorporation{CorporationID: int64(i + 1), Name: fmt.Sprintf("Corp %d", i+1), Ticker: "CORP"}
	}
	version := entityPickerVersion(corps)
	if version == "" {
		t.Fatal("large directory should have an identifier")
	}
	render := func(picker string) string {
		w := httptest.NewRecorder()
		v := entityMembersView{Kind: "alliance", ID: 5, Sort: "name", CorpID: 5, Corps: api.EntityCorporationsData{Corporations: corps}, Data: api.EntityMembersData{Page: 1}, PickerVersion: picker}
		if err := entityMembers(v).Render(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		return w.Body.String()
	}
	for _, tc := range []struct {
		picker  string
		partial bool
	}{{"", false}, {version, true}, {"unknown", false}} {
		text := render(tc.picker)
		if strings.Contains(text, "data-member-retain-picker=") != tc.partial || strings.Contains(text, "data-member-corp=") == tc.partial || !strings.Contains(text, "Corp 5 [CORP]") || !strings.Contains(text, "in Corp 5") {
			t.Fatalf("incorrect options or current selection for picker %q", tc.picker)
		}
	}
	corps[1].Name = "Renamed"
	if text := render(version); !strings.Contains(text, "Renamed") || strings.Contains(text, "data-member-retain-picker=") {
		t.Fatal("changed directory reused stale options")
	}
	if v := entityPickerVersion(corps[:2]); v != "" {
		t.Fatal("small pickers should be self-contained")
	}
}

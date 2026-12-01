package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/eve-kill/shrike/internal/fitting"
)

func TestFittingRoutesRegisterCanonicalAndFrontendAliases(t *testing.T) {
	mux := http.NewServeMux()
	a := humago.New(mux, huma.DefaultConfig("test", "test"))
	registerFittingRoutes(a, Options{})

	for _, route := range []struct {
		method, path string
	}{
		{http.MethodPost, "/fittings"},
		{http.MethodPost, "/fit"},
		{http.MethodGet, "/fittings/{id}"},
		{http.MethodGet, "/fit/{fit_id}"},
		{http.MethodPatch, "/fittings/{id}"},
		{http.MethodDelete, "/fittings/{id}"},
		{http.MethodPut, "/fittings/{id}/rating"},
		{http.MethodGet, "/fittings/community/latest"},
		{http.MethodGet, "/fits/community-latest"},
		{http.MethodGet, "/fittings/trending"},
		{http.MethodGet, "/fits/flavors-of-the-week"},
		{http.MethodGet, "/fittings/search"},
		{http.MethodGet, "/fits/search"},
		{http.MethodGet, "/fittings/ships/{id}/families"},
		{http.MethodGet, "/item/{id}/fittings"},
		{http.MethodGet, "/fittings/ships/{id}/metadata"},
		{http.MethodGet, "/item/{id}/fit-meta"},
	} {
		item := a.OpenAPI().Paths[route.path]
		if item == nil {
			t.Errorf("%s %s path is missing", route.method, route.path)
			continue
		}
		var exists bool
		switch route.method {
		case http.MethodGet:
			exists = item.Get != nil
		case http.MethodPost:
			exists = item.Post != nil
		case http.MethodPatch:
			exists = item.Patch != nil
		case http.MethodPut:
			exists = item.Put != nil
		case http.MethodDelete:
			exists = item.Delete != nil
		}
		if !exists {
			t.Errorf("%s %s operation is missing", route.method, route.path)
		}
	}
}

func TestTrendingFittingsModeContract(t *testing.T) {
	mux := http.NewServeMux()
	a := humago.New(mux, huma.DefaultConfig("test", "test"))
	registerFittingRoutes(a, Options{})

	for _, path := range []string{"/fittings/trending", "/fits/flavors-of-the-week"} {
		operation := a.OpenAPI().Paths[path].Get
		if operation == nil || len(operation.Parameters) != 1 {
			t.Fatalf("%s parameters = %#v", path, operation)
		}
		parameter := operation.Parameters[0]
		if parameter.Name != "mode" || parameter.Schema.Default != "kills" ||
			!reflect.DeepEqual(parameter.Schema.Enum, []any{"kills", "final_blows", "losses"}) {
			t.Errorf("%s mode parameter = %#v", path, parameter)
		}
	}

	_, err := trendingFittingsHandler(Options{})(context.Background(), &legacyRequest{
		Query: url.Values{"mode": {"invalid"}},
	})
	var apiErr *legacyAPIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest {
		t.Fatalf("invalid mode error = %#v", err)
	}
}

func TestDoctrineEntityTypeContract(t *testing.T) {
	mux := http.NewServeMux()
	a := humago.New(mux, huma.DefaultConfig("test", "test"))
	registerFittingRoutes(a, Options{})

	for _, path := range []string{"/fittings/doctrines/alliances", "/fits/top-alliance-doctrines"} {
		operation := a.OpenAPI().Paths[path].Get
		if operation == nil || len(operation.Parameters) != 1 {
			t.Fatalf("%s parameters = %#v", path, operation)
		}
		parameter := operation.Parameters[0]
		if parameter.Name != "entity_type" || parameter.Schema.Default != "alliance" ||
			!reflect.DeepEqual(parameter.Schema.Enum, []any{"alliance", "corporation"}) {
			t.Errorf("%s entity_type parameter = %#v", path, parameter)
		}
	}

	_, err := allianceDoctrineHandler(Options{})(context.Background(), &legacyRequest{
		Query: url.Values{"entity_type": {"invalid"}},
	})
	var apiErr *legacyAPIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest {
		t.Fatalf("invalid entity type error = %#v", err)
	}
}

// Decoding from JSON rather than building the struct by hand keeps the test on
// the path a request actually takes, so a tag or a field type that stops
// matching the wire format fails here.
func decodeFittingCreate(t *testing.T, payload string) (*fittingCreateBody, error) {
	t.Helper()
	return decodeJSONBody[fittingCreateBody](
		&legacyRequest{Body: strings.NewReader(payload)}, fittingBodyLimit,
	)
}

func TestValidateCreateFittingNormalizesAndValidatesItems(t *testing.T) {
	body, err := decodeFittingCreate(t, `{
		"ship_type_id": 587,
		"name": "  Rifter PvP  ",
		"description": "",
		"visibility": 3,
		"items": [
			{"slot_group":1,"ordinal":0,"type_id":2001,"state":2,"charge_type_id":null},
			{"slot_group":6,"ordinal":0,"type_id":2002,"state":0,"quantity":5}
		]
	}`)
	if err != nil {
		t.Fatal(err)
	}

	got, err := validateCreateFitting(body)
	if err != nil {
		t.Fatal(err)
	}
	if *got.ShipTypeID != 587 || *got.Name != "Rifter PvP" ||
		got.Description != nil || *got.Visibility != 3 {
		t.Errorf("validated header = %#v", got)
	}
	if len(got.Items) != 2 || got.Items[0].Quantity != 1 ||
		got.Items[1].Quantity != 5 {
		t.Errorf("validated items = %#v", got.Items)
	}

	// A module slot may only hold one of a thing.
	modules, err := decodeFittingCreate(t, `{
		"ship_type_id": 587, "name": "Rifter PvP", "visibility": 3,
		"items": [{"slot_group":1,"ordinal":0,"type_id":2001,"state":2,"quantity":2}]
	}`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = validateCreateFitting(modules)
	var apiErr *legacyAPIError
	if !errors.As(err, &apiErr) || apiErr.Status != 422 ||
		!strings.Contains(apiErr.Message, "must be 1 for module slots") {
		t.Fatalf("module quantity error = %#v", err)
	}
}

func TestValidateFittingItemsRejectsDuplicateSlots(t *testing.T) {
	body, err := decodeFittingCreate(t, `{
		"ship_type_id": 587, "name": "Dupe", "visibility": 0,
		"items": [
			{"slot_group":2,"ordinal":3,"type_id":10,"state":1},
			{"slot_group":2,"ordinal":3,"type_id":11,"state":1}
		]
	}`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = validateFittingItems(body.Items)
	var apiErr *legacyAPIError
	if !errors.As(err, &apiErr) ||
		apiErr.Message != "Duplicate slot_group=2 ordinal=3 at items[1]" {
		t.Fatalf("duplicate error = %#v", err)
	}
}

// An absent description leaves the stored text alone; an explicit null clears
// it. The fitting editor relies on both.
func TestFittingUpdateSeparatesAbsentFromClearedDescription(t *testing.T) {
	decode := func(payload string) *fittingUpdateBody {
		t.Helper()
		body, err := decodeJSONBody[fittingUpdateBody](
			&legacyRequest{Body: strings.NewReader(payload)}, fittingBodyLimit,
		)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}

	patch, err := validateUpdateFitting(decode(`{"name":"Renamed"}`))
	if err != nil {
		t.Fatal(err)
	}
	if patch.HasDescription {
		t.Error("an absent description was treated as an update")
	}

	patch, err = validateUpdateFitting(decode(`{"description":null}`))
	if err != nil {
		t.Fatal(err)
	}
	if !patch.HasDescription || patch.Description != nil {
		t.Errorf("null description = %#v, want a cleared update", patch.Description)
	}
}

func TestFittingSearchFilterParserPreservesFrontendContract(t *testing.T) {
	got, err := parseFittingSearchFilters(`[
		{"role_id":"armor-rep","op":">=","count":2},
		{"type_id":2048,"type_name":"Damage Control II","op":"=","count":1}
	]`)
	if err != nil {
		t.Fatal(err)
	}
	want := []fittingSearchFilter{
		{Kind: "role", RoleID: "armor-rep", Op: ">=", Count: 2},
		{
			Kind: "type", TypeID: 2048, TypeName: "Damage Control II",
			Op: "=", Count: 1,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filters = %#v, want %#v", got, want)
	}
	for raw, message := range map[string]string{
		`{}`: "filters must be an array",
		`[{"role_id":"nope","op":"=","count":1}]`:       `unknown role_id "nope"`,
		`[{"role_id":"armor-rep","op":"!=","count":1}]`: `unsupported op "!="`,
		`[{"type_id":1,"op":"=","count":17}]`:           "count must be an integer 0..16",
	} {
		_, err := parseFittingSearchFilters(raw)
		var apiErr *legacyAPIError
		if !errors.As(err, &apiErr) || apiErr.Message != message {
			t.Errorf("parse %s error = %#v, want %q", raw, err, message)
		}
	}
}

func TestFittingSearchPaginationMatchesJavaScriptClamp(t *testing.T) {
	req := &legacyRequest{Query: url.Values{
		"limit":  {"12.9"},
		"offset": {"-4"},
	}}
	if got := fittingSearchPageNumber(req, "limit", 24, 1, 50); got != 12 {
		t.Errorf("limit = %d, want 12", got)
	}
	if got := fittingSearchPageNumber(req, "offset", 0, 0, 1<<31-1); got != 0 {
		t.Errorf("offset = %d, want 0", got)
	}
}

func TestFittingSearchSupportsSharedStatisticFilters(t *testing.T) {
	req := &legacyRequest{Query: url.Values{
		"sort":             {"npc_ehp"},
		"npc_profile":      {"guristas"},
		"min_npc_ehp":      {"150000"},
		"max_speed":        {"2200"},
		"min_armor_repair": {"100"},
	}}
	statQuery, err := parseFittingStatQuery(req)
	if err != nil {
		t.Fatal(err)
	}
	query, args, err := buildFittingSearchQuery(req, 29990, nil, nil, statQuery, 24, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"stats.max_velocity <=", "stats.armor_effective_repair >=", "'npc_profile', 'guristas'", "'npc_ehp'"} {
		if !strings.Contains(query, fragment) {
			t.Errorf("query does not contain %q", fragment)
		}
	}
	if len(args) != 6 {
		t.Fatalf("args = %#v, want ship, limit, offset, and three statistic bounds", args)
	}
}

func TestGenerateFittingIDUsesFrontendLengthAndAlphabet(t *testing.T) {
	id, err := generateFittingID()
	if err != nil {
		t.Fatal(err)
	}
	if len(id) != fittingIDLength {
		t.Fatalf("fit ID length = %d, want %d", len(id), fittingIDLength)
	}
	for _, character := range id {
		if !strings.ContainsRune(fittingIDAlphabet, character) {
			t.Fatalf("fit ID %q contains invalid character %q", id, character)
		}
	}
}

func TestShipFittingMetadataCountsLossesAndDistinctModuleGroups(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_fit_metadata_")
	if _, err := pool.Exec(ctx, `
		INSERT INTO inv_groups (group_id, name) VALUES (10,'Defense'), (20,'Speed');
		INSERT INTO inv_types (type_id, group_id) VALUES (100,10), (200,20);
		INSERT INTO fittings (fit_hash, family_hash, ship_type_id)
		VALUES ('full','f',587), ('speed','s',587), ('empty','e',593);
		INSERT INTO fitting_items (fit_hash, slot_group, ordinal, type_id)
		VALUES ('full',1,0,100), ('full',1,1,100), ('full',2,0,200),
		       ('speed',2,0,200), ('speed',6,0,100);
		INSERT INTO killmail_fittings (killmail_id, fit_hash, ship_type_id, kill_time)
		VALUES (1,'full',587,now()), (2,'full',587,now()), (3,'speed',587,now()),
		       (4,'full',587,now() - interval '91 days'), (5,'empty',593,now());
		INSERT INTO inv_groups (group_id, name) SELECT id, 'Tie' FROM generate_series(51,66) AS id;
		INSERT INTO inv_types (type_id, group_id) SELECT id + 1000, id FROM generate_series(51,66) AS id;
		INSERT INTO fittings (fit_hash, family_hash, ship_type_id) VALUES ('ties','t',594), ('blank','b',594);
		INSERT INTO fitting_items (fit_hash, slot_group, ordinal, type_id)
		SELECT 'ties', 1, id - 51, id + 1000 FROM generate_series(51,66) AS id;
		INSERT INTO killmail_fittings (killmail_id, fit_hash, ship_type_id, kill_time) VALUES (6,'ties',594,now());
		INSERT INTO killmail_fittings (killmail_id, fit_hash, ship_type_id, kill_time)
		SELECT id, 'blank', 594, now() FROM generate_series(7,25) AS id;`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO fitting_stats
		(fit_hash, ship_type_id, dps_with_reload, engine_version, sde_version)
		VALUES ('speed',587,150,$1,$2)`, fitting.DogmaEngineVersion, fitting.DogmaSDEVersion); err != nil {
		t.Fatal(err)
	}
	handler := shipFittingMetadataHandler(Options{DB: pool})
	tiedGroups := make([]UniverseFitMetaGroup, 0, 15)
	for id := int64(51); id < 66; id++ {
		tiedGroups = append(tiedGroups, UniverseFitMetaGroup{id, "Tie", 1, 5})
	}
	for _, tc := range []struct {
		ship    string
		filters url.Values
		total   int64
		groups  []UniverseFitMetaGroup
	}{
		{"587", nil, 3, []UniverseFitMetaGroup{{20, "Speed", 3, 100}, {10, "Defense", 2, 66.7}}},
		{"587", url.Values{"min_dps": {"100"}}, 1, []UniverseFitMetaGroup{{20, "Speed", 1, 100}}},
		{"587", url.Values{"groups": {"10,20"}}, 3, []UniverseFitMetaGroup{{20, "Speed", 3, 100}, {10, "Defense", 2, 66.7}}},
		{"587", url.Values{"min_dps": {"500"}}, 0, []UniverseFitMetaGroup{}},
		{"593", nil, 1, []UniverseFitMetaGroup{}},
		{"594", nil, 20, tiedGroups},
		{"999", nil, 0, []UniverseFitMetaGroup{}},
	} {
		payload, err := handler(ctx, &legacyRequest{Params: map[string]string{"id": tc.ship}, Query: tc.filters})
		if err != nil {
			t.Fatal(err)
		}
		meta, err := decodeLegacyPayload[UniverseFitMeta](payload)
		if err != nil || meta.TotalKills != tc.total || !reflect.DeepEqual(meta.Groups, tc.groups) {
			t.Errorf("hull %s, filters %v: got total %d and groups %+v, want %d and %+v, err %v",
				tc.ship, tc.filters, meta.TotalKills, meta.Groups, tc.total, tc.groups, err)
		}
	}
}

func TestShipFittingMetadataRejectsInvalidRequestsBeforeQuery(t *testing.T) {
	handler := shipFittingMetadataHandler(Options{})
	for _, req := range []*legacyRequest{
		{Params: map[string]string{"id": "-1"}},
		{Params: map[string]string{"id": "587"}, Query: url.Values{"groups": {"invalid"}}},
	} {
		_, err := handler(t.Context(), req)
		var status huma.StatusError
		if !errors.As(err, &status) || status.GetStatus() != http.StatusBadRequest {
			t.Fatalf("request %v returned %v, want HTTP 400", req, err)
		}
	}
}

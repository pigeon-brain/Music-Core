package main

import (
	"reflect"
	"testing"
)

func TestCompactArtistJoinersRequireIndependentEvidence(t *testing.T) {
	known := map[string]bool{"alpha": true, "beta": true, "gamma": true, "ゲスト": true}
	for _, name := range []string{"Alpha&Beta", "Alpha &Beta", "Alpha＆Beta", "Alpha　＆　Beta", "Alpha;Beta", "Alpha；Beta", "Alpha，Beta", "Alpha,Beta"} {
		if got := scanLocalArtistParts(name, known); !reflect.DeepEqual(got, []string{"Alpha", "Beta"}) {
			t.Errorf("%q: %v", name, got)
		}
		if got := scanLocalArtistParts(name, map[string]bool{"alpha": true}); !reflect.DeepEqual(got, []string{name}) {
			t.Errorf("unconfirmed component was split: %q: %v", name, got)
		}
		if !scanLocalArtistContextAmbiguous.MatchString(name) {
			t.Errorf("combined name accepted as independent evidence: %q", name)
		}
	}
	if got := scanLocalArtistParts("Alpha,Beta & Gamma", known); !reflect.DeepEqual(got, []string{"Alpha", "Beta", "Gamma"}) {
		t.Fatal(got)
	}
	for _, name := range []string{"STEINS;GATE", "AC/DC", "Earth, Wind & Fire", "Alpha&(Beta,Gamma)", "Alpha&Beta (broken"} {
		if got := scanLocalArtistParts(name, known); !reflect.DeepEqual(got, []string{name}) {
			t.Errorf("literal or malformed name changed: %q: %v", name, got)
		}
	}
}

func TestDottedFeatureWithoutFollowingSpace(t *testing.T) {
	for _, name := range []string{"Alpha feat.Beta", "Alpha ft.Beta", "Alpha feat.ゲスト"} {
		got := scanArtistSplit(name)
		if len(got) != 2 || got[0] != "Alpha" {
			t.Errorf("%q: %v", name, got)
		}
	}
	for _, name := range []string{"Alpha featuringBeta", "Alpha (feat.Beta)", "Alpha feat.", "Alpha (feat.Beta"} {
		if got := scanArtistSplit(name); !reflect.DeepEqual(got, []string{name}) {
			t.Errorf("literal or empty feature changed: %q: %v", name, got)
		}
	}
}

func TestCompactJoinersRespectStructuredArtistAndIdentity(t *testing.T) {
	const mbid = "11111111-1111-4111-8111-111111111111"
	resolution := scanLocalArtistResolution{known: map[string]bool{"alpha": true, "beta": true}, literal: map[string]bool{}, identified: map[string]string{}}
	for _, raw := range []map[string]any{
		{"ARTISTS": []any{"Alpha&Beta"}},
		{"ARTIST": []any{"Alpha&Beta"}, "MUSICBRAINZ_ARTISTID": []any{mbid}},
	} {
		tags := map[string]any{"artist": "Alpha&Beta"}
		old, _, err := scanBuildArtistIndex(tags, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		next, _, err := scanLocalResolveArtistIndex(tags, raw, old, resolution)
		if err != nil {
			t.Fatal(err)
		}
		credits := next.Values["artist_credits"].([]any)
		if len(credits) != 1 || credits[0].(map[string]any)["name"] != "Alpha&Beta" {
			t.Fatalf("protected credit split: %v", credits)
		}
	}
}

func TestEvidencePreservesNamesWhileResolvingOtherRoles(t *testing.T) {
	const mbid = "11111111-1111-4111-8111-111111111111"
	tags := map[string]any{"artist": "Alpha&Beta", "composer": "Alpha&Beta"}
	raw := map[string]any{}
	old, _, err := scanBuildArtistIndex(tags, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := scanArtistHash([]any{tags, raw})
	if err != nil {
		t.Fatal(err)
	}
	evidence := map[string]any{"source_hash": hash, "credits": []any{
		map[string]any{"name": "Alpha&Beta", "role": "primary", "position": 0, "musicbrainz_id": mbid, "source": "musicbrainz"},
	}}
	old.FileCredits["evidence"] = scanArtistCopy(evidence)
	old.SourceHash = ""
	old, _, err = scanBuildArtistIndex(tags, raw, old)
	if err != nil {
		t.Fatal(err)
	}
	resolution := scanLocalArtistResolution{known: map[string]bool{"alpha": true, "beta": true}, literal: map[string]bool{}, identified: map[string]string{normalized("Alpha&Beta"): mbid}}
	next, changed, err := scanLocalResolveArtistIndex(tags, raw, old, resolution)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("unidentified composer was left behind")
	}
	credits := next.Values["artist_credits"].([]any)
	if len(credits) != 2 {
		t.Fatalf("evidence name was split: %v", credits)
	}
	for _, item := range credits {
		c := item.(map[string]any)
		if c["name"] != "Alpha&Beta" || c["musicbrainz_id"] != mbid || c["id"] != scanArtistIdentity("Alpha&Beta", mbid) {
			t.Fatalf("identity mismatch: %v", c)
		}
		if c["role"] == "primary" && c["source"] != "musicbrainz" {
			t.Fatal("authoritative evidence changed")
		}
	}
	if !reflect.DeepEqual(next.FileCredits["evidence"], evidence) {
		t.Fatal("saved online evidence changed")
	}
	again, changed, err := scanLocalResolveArtistIndex(tags, raw, next, resolution)
	if err != nil || changed || again != next {
		t.Fatalf("non-idempotent: changed=%v err=%v", changed, err)
	}
	resolution.identified = map[string]string{}
	ambiguous, changed, err := scanLocalResolveArtistIndex(tags, raw, next, resolution)
	if err != nil || !changed {
		t.Fatalf("ambiguous inference retained: %v", err)
	}
	for _, item := range ambiguous.Values["artist_credits"].([]any) {
		c := item.(map[string]any)
		if c["role"] == "composer" && c["musicbrainz_id"] != nil {
			t.Fatal("ambiguous name linked")
		}
		if c["role"] == "primary" && c["musicbrainz_id"] != mbid {
			t.Fatal("explicit ID removed")
		}
	}
}

func TestCompactArtistReconcilePreservesSourceAndIsIdempotent(t *testing.T) {
	tags := map[string]any{"artist": "Alpha&Beta", "album_artist": "Ensemble", "composer": "Composer"}
	raw := map[string]any{"ARTIST": []any{"Alpha&Beta"}}
	before, _ := scanArtistHash([]any{tags, raw})
	old, _, err := scanBuildArtistIndex(tags, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := scanLocalArtistResolution{known: map[string]bool{"alpha": true, "beta": true}, literal: map[string]bool{}, identified: map[string]string{}}
	next, changed, err := scanLocalResolveArtistIndex(tags, raw, old, r)
	if err != nil || !changed {
		t.Fatalf("reconcile: %v %v", changed, err)
	}
	if got := next.Values["artist"].([]any); !reflect.DeepEqual(got, []any{"Alpha", "Beta"}) {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(next.Values["album_artist"], old.Values["album_artist"]) || !reflect.DeepEqual(next.Values["composer"], old.Values["composer"]) {
		t.Fatal("unrelated roles changed")
	}
	same, changed, err := scanLocalResolveArtistIndex(tags, raw, next, r)
	if err != nil || changed || same != next {
		t.Fatal("repeated reconciliation changed stable index")
	}
	after, _ := scanArtistHash([]any{tags, raw})
	if before != after {
		t.Fatal("source tags mutated")
	}
}

func TestArtistEvidenceKeepsNamesButResolvesOtherRoles(t *testing.T) {
	const singerID = "11111111-1111-4111-8111-111111111111"
	const composerID = "22222222-2222-4222-8222-222222222222"
	tags := map[string]any{"artist": "Alpha&Beta", "composer": "Composer"}
	raw := map[string]any{}
	row, _, err := scanBuildArtistIndex(tags, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	metadataHash, _ := scanArtistHash([]any{tags, raw})
	evidence := map[string]any{"source_hash": metadataHash, "credits": []any{map[string]any{"name": "Alpha&Beta", "role": "primary", "position": 0, "source": "musicbrainz", "musicbrainz_id": singerID}}, "evidence": []any{}}
	row.FileCredits["evidence"] = evidence
	old, _, err := scanBuildArtistIndex(tags, raw, row)
	if err != nil {
		t.Fatal(err)
	}
	r := scanLocalArtistResolution{known: map[string]bool{"alpha": true, "beta": true}, literal: map[string]bool{}, identified: map[string]string{"composer": composerID}}
	next, changed, err := scanLocalResolveArtistIndex(tags, raw, old, r)
	if err != nil || !changed {
		t.Fatalf("reconcile: %v %v", changed, err)
	}
	var singers, composers int
	for _, v := range next.Values["artist_credits"].([]any) {
		c := v.(map[string]any)
		if c["role"] == "primary" {
			singers++
			if c["name"] != "Alpha&Beta" || c["musicbrainz_id"] != singerID || c["source"] != "musicbrainz" {
				t.Fatal(c)
			}
		}
		if c["role"] == "composer" {
			composers++
			if c["musicbrainz_id"] != composerID || c["source"] != "identified_name" {
				t.Fatal(c)
			}
		}
	}
	if singers != 1 || composers != 1 || !reflect.DeepEqual(next.FileCredits["evidence"], evidence) {
		t.Fatal("evidence or roles changed")
	}
	_, changed, err = scanLocalResolveArtistIndex(tags, raw, next, r)
	if err != nil || changed {
		t.Fatal("evidence reconciliation is not idempotent")
	}
	// Explicit manual names remain authoritative even when a name has a unique ID.
	next.Override = []any{map[string]any{"name": "Composer", "role": "primary", "musicbrainz_id": nil}}
	manual, _, err := scanBuildArtistIndex(tags, raw, next)
	if err != nil {
		t.Fatal(err)
	}
	kept, _, err := scanLocalResolveArtistIndex(tags, raw, manual, r)
	if err != nil {
		t.Fatal(err)
	}
	c := kept.Values["artist_credits"].([]any)[0].(map[string]any)
	if c["source"] != "manual" || c["musicbrainz_id"] != nil || c["id"] != scanArtistIdentity("Composer", nil) {
		t.Fatal("manual identity replaced")
	}
}

func TestArtistCompactPostgresReconcile(t *testing.T) {
	ctx, s, other, _ := artistEditFixture(t)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	index := func(id, tagJSON, rawJSON string) {
		t.Helper()
		if _, err = tx.Exec(ctx, `UPDATE file_assets SET tags=$2::jsonb,raw_tags=$3::json WHERE id=$1`, id, tagJSON, rawJSON); err != nil {
			t.Fatal(err)
		}
		var tags, raw map[string]any
		if err = tracksDecode([]byte(tagJSON), &tags); err != nil {
			t.Fatal(err)
		}
		if err = tracksDecode([]byte(rawJSON), &raw); err != nil {
			t.Fatal(err)
		}
		if err = scanIndexArtists(ctx, tx, id, sourcePlaylistTestLibrary, tags, raw); err != nil {
			t.Fatal(err)
		}
		if err = scanRefreshCatalog(ctx, tx, id, tags); err != nil {
			t.Fatal(err)
		}
	}
	index(sourcePlaylistTestAsset, `{"artist":["Alpha＆Beta"],"title":"Synthetic","album":"Synthetic"}`, `{}`)
	const support = `{"artist":["Alpha","Beta"],"title":"Synthetic","album":"Synthetic"}`
	index(other, support, `{"ARTISTS":["Alpha","Beta"]}`)
	var before, after []byte
	const original = `SELECT jsonb_agg(jsonb_build_array(id,tags,raw_tags) ORDER BY id) FROM file_assets`
	if err = tx.QueryRow(ctx, original).Scan(&before); err != nil {
		t.Fatal(err)
	}
	changed, err := scanReconcileArtists(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("expected one combined asset, got %d", changed)
	}
	var names []string
	if err = tx.QueryRow(ctx, `SELECT array_agg(credited_name ORDER BY position) FROM track_artists WHERE asset_id=$1 AND role='primary'`, sourcePlaylistTestAsset).Scan(&names); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names, []string{"Alpha", "Beta"}) {
		t.Fatalf("relationship not split: %v", names)
	}
	changed, err = scanReconcileArtists(ctx, tx)
	if err != nil || changed != 0 {
		t.Fatalf("second reconciliation changed %d: %v", changed, err)
	}
	if err = tx.QueryRow(ctx, original).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("reconciliation changed original file metadata")
	}

	const revisionQuery = `SELECT catalog_revision FROM libraries WHERE id=$1`
	var revision int
	if err = tx.QueryRow(ctx, revisionQuery, sourcePlaylistTestLibrary).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		raw      string
		names    []string
		inferred bool
	}{
		{`{"ARTISTS":["Alpha","Beta","Alpha&Beta"]}`, []string{"Alpha＆Beta"}, false},
		{`{"ARTISTS":["Alpha","Beta"],"MUSICBRAINZ_ARTISTID":["11111111-1111-4111-8111-111111111111","22222222-2222-4222-8222-222222222222"]}`, []string{"Alpha", "Beta"}, true},
		{`{"ARTISTS":["Alpha","Beta","Alpha&Beta"],"MUSICBRAINZ_ARTISTID":["11111111-1111-4111-8111-111111111111","22222222-2222-4222-8222-222222222222","33333333-3333-4333-8333-333333333333"]}`, []string{"Alpha＆Beta"}, true},
		{`{"ARTISTS":["Alpha","Beta"]}`, []string{"Alpha", "Beta"}, false},
		{`{"ARTISTS":["Unrelated"]}`, []string{"Alpha＆Beta"}, false},
	} {
		index(other, support, step.raw)
		changed, err = scanReconcileArtists(ctx, tx)
		if err != nil || changed != 1 {
			t.Fatalf("expected one update after evidence changed: %d, %v", changed, err)
		}
		var inferred bool
		if err = tx.QueryRow(ctx, `SELECT array_agg(credited_name ORDER BY position),bool_and(source='identified_name') FROM track_artists WHERE asset_id=$1 AND role='primary'`, sourcePlaylistTestAsset).Scan(&names, &inferred); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(names, step.names) || inferred != step.inferred {
			t.Fatalf("after %s: got %v (inferred=%v), want %v (inferred=%v)", step.raw, names, inferred, step.names, step.inferred)
		}
		if changed, err = scanReconcileArtists(ctx, tx); err != nil || changed != 0 {
			t.Fatalf("second reconciliation changed %d: %v", changed, err)
		}
		var nextRevision int
		if err = tx.QueryRow(ctx, revisionQuery, sourcePlaylistTestLibrary).Scan(&nextRevision); err != nil || nextRevision != revision+1 {
			t.Fatalf("expected exactly one revision update: %d to %d, %v", revision, nextRevision, err)
		}
		revision = nextRevision
	}
}

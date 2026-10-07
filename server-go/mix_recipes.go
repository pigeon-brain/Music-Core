package main

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type mixRecipeDocument struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Version int64           `json:"version"`
	Recipe  json.RawMessage `json:"recipe"`
}

type storedMixRecipe struct {
	mixRecipeDocument
	Owner string
}

func mixRecipeMissing() error { return &coreHTTPError{404, "믹스를 찾을 수 없습니다."} }

func scanMixRecipe(row pgx.Row) (*storedMixRecipe, error) {
	var item storedMixRecipe
	err := row.Scan(&item.ID, &item.Owner, &item.Name, &item.Recipe, &item.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &item, err
}

const mixRecipeSelect = `SELECT id,owner_id,name,config,version FROM mix_recipes WHERE id=$1`

func (s *server) listMixRecipes(ctx context.Context, auth string) ([]mixRecipeDocument, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id,name,config,version FROM mix_recipes WHERE owner_id=$1 ORDER BY name`, actor.User)
	if err != nil {
		return nil, err
	}
	items := []mixRecipeDocument{}
	for rows.Next() {
		var item mixRecipeDocument
		if err = rows.Scan(&item.ID, &item.Name, &item.Recipe, &item.Version); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err == nil {
		err = tx.Commit(ctx)
	}
	return items, err
}

// Match Discovery.references: playlist ownership and sonic seed library access.
// Unavailable seeds are valid references; exclude_asset_ids are not authorized
// at save time in Python and must not introduce an extra permission restriction.
func checkMixRecipeReferences(ctx context.Context, tx pgx.Tx, actor principal, recipe map[string]any) error {
	for _, value := range recipe["sources"].([]any) {
		source := value.(map[string]any)
		switch source["kind"] {
		case "playlist":
			var owned bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM playlists WHERE id=$1 AND owner_id=$2)`, source["playlist_id"], actor.User).Scan(&owned); err != nil {
				return err
			}
			if !owned {
				return &coreHTTPError{404, "재생 목록을 찾을 수 없습니다."}
			}
		case "sonic":
			var library string
			err := tx.QueryRow(ctx, `SELECT library_id FROM file_assets WHERE id=$1`, source["seed_asset_id"]).Scan(&library)
			if errors.Is(err, pgx.ErrNoRows) {
				return &coreHTTPError{404, "곡을 찾을 수 없습니다."}
			}
			if err != nil {
				return err
			}
			permitted := false
			for _, id := range actor.Libraries {
				if id == library {
					permitted = true
					break
				}
			}
			if !permitted {
				return &coreHTTPError{404, "곡을 찾을 수 없습니다."}
			}
		}
	}
	return nil
}

func mixRecipeWriteError(err error) error {
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && strings.HasPrefix(constraint.Code, "23") {
		return &coreHTTPError{409, "동시에 믹스를 저장했습니다. 다시 불러오세요."}
	}
	return err
}

func (s *server) saveMixRecipe(ctx context.Context, auth, id string, input mixRecipeInput) (*mixRecipeDocument, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return nil, err
	}
	if err = checkMixRecipeReferences(ctx, tx, actor, input.Recipe); err != nil {
		return nil, err
	}
	old, err := scanMixRecipe(tx.QueryRow(ctx, mixRecipeSelect, id))
	if err != nil {
		return nil, err
	}
	config, err := json.Marshal(input.Recipe)
	if err != nil {
		return nil, err
	}
	if old == nil {
		if input.Version.Sign() != 0 {
			return nil, &coreHTTPError{409, "믹스가 삭제됐습니다."}
		}
		_, err = tx.Exec(ctx, `INSERT INTO mix_recipes (id,owner_id,name,config,version) VALUES ($1,$2,$3,$4,1)`, id, actor.User, input.Name, config)
	} else {
		if old.Owner != actor.User {
			return nil, mixRecipeMissing()
		}
		if input.Version.Sign() == 0 && old.Version == 1 && old.Name == input.Name {
			var previous any
			if err = tracksDecode(old.Recipe, &previous); err != nil {
				return nil, err
			}
			if mixRecipeJSONEqual(previous, input.Recipe) {
				return &old.mixRecipeDocument, nil
			}
		}
		if input.Version.Cmp(big.NewInt(old.Version)) != 0 {
			return nil, &coreHTTPError{409, "다른 곳에서 믹스가 변경됐습니다. 다시 불러오세요."}
		}
		var changed pgconn.CommandTag
		changed, err = tx.Exec(ctx, `UPDATE mix_recipes SET name=$2,config=$3,version=version+1 WHERE id=$1 AND version=$4`, id, input.Name, config, old.Version)
		if err == nil && changed.RowsAffected() != 1 {
			return nil, &coreHTTPError{409, "다른 곳에서 믹스가 변경됐습니다. 다시 불러오세요."}
		}
	}
	if err != nil {
		return nil, mixRecipeWriteError(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, mixRecipeWriteError(err)
	}
	// Python expires the ORM state after commit and reads the stored document.
	stored, err := scanMixRecipe(s.pool.QueryRow(ctx, mixRecipeSelect, id))
	if err != nil {
		return nil, err
	}
	if stored == nil || stored.Owner != actor.User {
		return nil, mixRecipeMissing()
	}
	return &stored.mixRecipeDocument, nil
}

func (s *server) removeMixRecipe(ctx context.Context, auth, id string, version *big.Int) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticate(ctx, tx, auth)
	if err != nil {
		return err
	}
	old, err := scanMixRecipe(tx.QueryRow(ctx, mixRecipeSelect, id))
	if err != nil {
		return err
	}
	if old == nil || old.Owner != actor.User {
		return mixRecipeMissing()
	}
	if version.Cmp(big.NewInt(old.Version)) != 0 {
		return &coreHTTPError{409, "믹스가 변경됐습니다. 다시 불러오세요."}
	}
	changed, err := tx.Exec(ctx, `DELETE FROM mix_recipes WHERE id=$1 AND version=$2`, id, old.Version)
	if err != nil {
		return err
	}
	if changed.RowsAffected() != 1 {
		return &coreHTTPError{409, "믹스가 변경됐습니다. 다시 불러오세요."}
	}
	return tx.Commit(ctx)
}

func (s *server) serveMixRecipes(w http.ResponseWriter, r *http.Request) bool {
	var id string
	if r.URL.Path == "/api/mix/recipes" {
		if r.Method != http.MethodGet {
			return s.rejectCoreMethod(w, r, "GET")
		}
		// Query parameters are ignored by the Python collection route.
	} else {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) != 4 || parts[0] != "api" || parts[1] != "mix" || parts[2] != "recipes" {
			return false
		}
		if r.Method != http.MethodPut && r.Method != http.MethodDelete {
			return s.rejectCoreMethod(w, r, "PUT, DELETE")
		}
		id = parts[3]
	}
	var input mixRecipeInput
	var version *big.Int
	var raw []byte
	if r.Method == http.MethodPut {
		var ok bool
		raw, ok = readCoreJSONBody(r)
		if !ok {
			return s.rejectCoreValidation(w, r, raw, false)
		}
		var err error
		if input, err = parseMixRecipeInput(raw); err != nil {
			return s.rejectCoreValidation(w, r, raw, false)
		}
	} else if r.Method == http.MethodDelete {
		values := r.URL.Query()["expected_version"]
		if len(values) == 0 {
			return s.rejectCoreValidation(w, r, nil, false)
		}
		var err error
		if version, err = tracksInteger(values[len(values)-1], true); err != nil || version.Sign() < 1 {
			return s.rejectCoreValidation(w, r, nil, false)
		}
	}
	if id != "" {
		var err error
		if id, err = tracksUUID(id); err != nil {
			return s.rejectCoreValidation(w, r, raw, false)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	var result any
	var err error
	switch r.Method {
	case http.MethodGet:
		result, err = s.listMixRecipes(ctx, r.Header.Get("Authorization"))
	case http.MethodPut:
		result, err = s.saveMixRecipe(ctx, r.Header.Get("Authorization"), id, input)
	case http.MethodDelete:
		err = s.removeMixRecipe(ctx, r.Header.Get("Authorization"), id, version)
		result = map[string]bool{"deleted": true}
	}
	if err != nil {
		writeCoreFailure(w, r, err, "믹스를 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Mix-Recipes", "go-postgresql")
	_ = json.NewEncoder(w).Encode(result)
	return true
}

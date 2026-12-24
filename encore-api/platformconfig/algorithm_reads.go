package platformconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// Deployments export the registry from the same worker build using
// cmd/algorithm-catalog. Never infer availability from historical installs.
type catalogAlgorithm struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Enterprise  bool   `json:"enterprise"`
	Installed   bool   `json:"installed"`
}

var algorithmID = regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$")

func configuredAlgorithms() ([]catalogAlgorithm, bool) {
	var list []catalogAlgorithm
	if json.Unmarshal([]byte(os.Getenv("TP_ALGORITHM_CATALOG_JSON")), &list) != nil || len(list) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	for _, item := range list {
		if !algorithmID.MatchString(item.ID) || seen[item.ID] || item.Name == "" || item.Version == "" || item.Installed {
			return nil, false
		}
		seen[item.ID] = true
	}
	return list, true
}

func algorithmFailure(w http.ResponseWriter, status, code int, message string) {
	writePlatformJSON(w, status, map[string]any{"code": code, "message": message})
}

func (s *Service) algorithmReader(w http.ResponseWriter, r *http.Request, path string) string {
	w.Header().Set("Cache-Control", "no-store")
	if len(r.Header.Values("X-Token")) != 1 || strings.TrimSpace(r.Header.Get("X-Token")) == "" || len(r.Header.Values("X-Api-Key")) != 0 {
		algorithmFailure(w, 401, 200001, "authenticated user session required")
		return ""
	}
	d, ok := s.pageIdentity(w, r, path)
	if !ok {
		return ""
	}
	if strings.TrimSpace(d.TenantID) == "" {
		algorithmFailure(w, 401, 200001, "authenticated tenant session required")
		return ""
	}
	if d.Roles[0] != "TENANT_ADMIN" && d.Roles[0] != "SYS_ADMIN" {
		algorithmFailure(w, 403, 201001, "tenant administrator required")
		return ""
	}
	return d.TenantID
}

func algorithmResult(w http.ResponseWriter, data any, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		algorithmFailure(w, 400, 100002, "设备或模板不存在")
	} else if err != nil {
		algorithmFailure(w, 503, 101001, "算法服务暂不可用")
	} else {
		writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "Success", "data": data})
	}
}

//encore:api auth raw sensitive method=GET path=/api/v1/algorithms
func (s *Service) Algorithms(w http.ResponseWriter, r *http.Request) {
	tenant := s.algorithmReader(w, r, "api/v1/algorithms")
	if tenant == "" {
		return
	}
	catalog, ok := configuredAlgorithms()
	if !ok {
		algorithmFailure(w, 503, 101001, "算法服务暂不可用")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := s.database.QueryContext(ctx, "SELECT algorithm_id FROM algorithm_installs WHERE tenant_id=$1", tenant)
	if err != nil {
		algorithmResult(w, nil, err)
		return
	}
	defer rows.Close()
	installed := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			algorithmResult(w, nil, err)
			return
		}
		installed[id] = true
	}
	for i := range catalog {
		catalog[i].Installed = installed[catalog[i].ID]
	}
	algorithmResult(w, catalog, rows.Err())
}

// Select the current owner, inherited bindings and device overrides in one
// snapshot. A disabled device override still takes priority over its template.
const algorithmBindingsSQL = `WITH owner AS (
 SELECT device_config_id AS parent FROM devices WHERE $2='device' AND tenant_id=$1 AND id=$3
 UNION ALL SELECT NULL FROM device_configs WHERE $2='template' AND tenant_id=$1 AND id=$3
), candidates AS (
 SELECT b.scope,b.scope_id,b.algorithm_id,b.input_key,b.output_key,b.sample_count,b.enabled,
 bool_or(b.scope='template' AND $2='device') OVER (PARTITION BY b.algorithm_id) AS has_template,
 row_number() OVER (PARTITION BY b.algorithm_id ORDER BY (b.scope=$2) DESC) AS priority
 FROM owner o JOIN algorithm_bindings b ON b.tenant_id=$1 AND
 ((b.scope=$2 AND b.scope_id=$3) OR (b.scope='template' AND o.parent<>'' AND b.scope_id=o.parent))
)
SELECT COALESCE((SELECT jsonb_agg(jsonb_build_object(
 'scope',b.scope,'scope_id',b.scope_id,'algorithm_id',b.algorithm_id,'input_key',b.input_key,
 'output_key',b.output_key,'window',b.sample_count,'enabled',b.enabled,
 'inherited',b.scope<>$2,'has_template',b.has_template) ORDER BY a.ord)
 FROM candidates b JOIN unnest($4::text[]) WITH ORDINALITY a(id,ord) ON a.id=b.algorithm_id
 WHERE priority=1),'[]'::jsonb) FROM owner`

const algorithmLogsSQL = `SELECT COALESCE((SELECT jsonb_agg(
 jsonb_build_object('algorithm_id',l.algorithm_id,'output_key',l.output_key,'created_at',l.created_at)
 || CASE WHEN l.value IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('value',l.value) END
 || CASE WHEN COALESCE(l.error,'')='' THEN '{}'::jsonb ELSE jsonb_build_object('error',l.error) END
 ORDER BY l.id DESC)
 FROM (SELECT id,algorithm_id,output_key,created_at,value,error FROM algorithm_runs
 WHERE tenant_id=$1 AND device_id=$2 ORDER BY id DESC LIMIT 50) l),'[]'::jsonb)
 FROM devices WHERE tenant_id=$1 AND id=$2`

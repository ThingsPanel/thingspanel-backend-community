package platformconfig

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Horizon publishes this catalog without caller credentials. Never forward a
// platform session, cookies or arbitrary query keys to the catalog host.
var catalogHTTP = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var errCatalog = errors.New("market catalog unavailable")

func catalogQuery(q url.Values) (url.Values, error) {
	out := url.Values{}
	for key, def := range map[string]int{"page": 1, "page_size": 20} {
		n := def
		if q.Get(key) != "" {
			v, err := strconv.Atoi(q.Get(key))
			if err != nil {
				return nil, err
			}
			if v > 0 {
				n = v
			}
		}
		out.Set(key, strconv.Itoa(n))
	}
	for _, key := range []string{"keyword", "category", "sort_by"} {
		if v := q.Get(key); v != "" {
			out.Set(key, v)
		}
	}
	return out, nil
}

func readMarketCatalog(ctx context.Context, base, id string, q url.Values) (map[string]any, error) {
	path := "api/market/templates"
	if id != "" {
		if uuid.Validate(id) != nil || len(id) != 36 {
			return nil, errCatalog
		}
		path += "/" + id
	}
	raw, err := marketCatalogGET(ctx, base, path, q)
	if err != nil {
		return nil, err
	}
	return decodeMarketCatalog(raw, id)
}

func marketCatalogGET(ctx context.Context, base, path string, q url.Values) ([]byte, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errCatalog
	}
	u = u.JoinPath(path)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errCatalog
	}
	res, err := catalogHTTP.Do(req)
	if err != nil {
		return nil, errCatalog
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errCatalog
	}
	const maxCatalog = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxCatalog+1))
	if err != nil || len(raw) > maxCatalog {
		return nil, errCatalog
	}
	return raw, nil
}

func decodeMarketCatalog(raw []byte, id string) (map[string]any, error) {
	var envelope struct {
		Code        *int
		Data        json.RawMessage
		Page, Total *int
		Size        *int `json:"page_size"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Code == nil || *envelope.Code != 0 {
		return nil, errCatalog
	}
	if id == "" {
		var list []json.RawMessage
		if json.Unmarshal(envelope.Data, &list) != nil || list == nil || envelope.Total == nil || *envelope.Total < len(list) || envelope.Page == nil || *envelope.Page < 1 || envelope.Size == nil || *envelope.Size < 1 {
			return nil, errCatalog
		}
		return map[string]any{"list": list, "page": *envelope.Page, "page_size": *envelope.Size, "total": *envelope.Total}, nil
	}
	var detail struct {
		Template map[string]json.RawMessage
		Versions json.RawMessage
	}
	if json.Unmarshal(envelope.Data, &detail) != nil {
		return nil, errCatalog
	}
	var returned string
	if json.Unmarshal(detail.Template["id"], &returned) != nil || returned != id {
		return nil, errCatalog
	}
	if len(detail.Versions) > 0 {
		detail.Template["versions"] = detail.Versions
	}
	out := make(map[string]any, len(detail.Template))
	for k, v := range detail.Template {
		out[k] = v
	}
	return out, nil
}

func serveMarketCatalog(w http.ResponseWriter, r *http.Request, id string, q url.Values) {
	base := strings.TrimSpace(os.Getenv("TP_MARKET_CATALOG_URL"))
	if base == "" {
		http.Error(w, "catalog not configured", 503)
		return
	}
	data, err := readMarketCatalog(r.Context(), base, id, q)
	if err != nil {
		http.Error(w, "catalog unavailable", 502)
		return
	}
	writePlatformJSON(w, 200, map[string]any{"code": 200, "message": "success", "data": data})
}

//encore:api auth raw sensitive method=GET path=/api/v1/device/template/market/list
func (s *Service) MarketTemplateList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.pageIdentity(w, r, "api/v1/device/template/market/list"); !ok {
		return
	}
	q, err := catalogQuery(r.URL.Query())
	if err != nil {
		http.Error(w, "invalid pagination", 400)
		return
	}
	serveMarketCatalog(w, r, "", q)
}

//encore:api auth raw sensitive method=GET path=/api/v1/device/template/market/detail/:market_id
func (s *Service) MarketTemplateDetail(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.pageIdentity(w, r, "api/v1/device/template/market/detail/:market_id"); !ok {
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/device/template/market/detail/")
	if len(id) != 36 || uuid.Validate(id) != nil {
		http.Error(w, "invalid template id", 400)
		return
	}
	serveMarketCatalog(w, r, id, nil)
}

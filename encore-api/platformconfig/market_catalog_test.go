package platformconfig

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"testing"
)

func TestMarketCatalogGuard(t *testing.T) {
	q, err := catalogQuery(url.Values{"keyword": {"设备&sort_by=bad"}, "token": {"private"}, "page": {"-1"}})
	parsed, _ := url.ParseQuery(q.Encode())
	if err != nil || parsed.Get("keyword") != "设备&sort_by=bad" || len(parsed) != 3 || parsed.Get("page") != "1" || parsed.Get("page_size") != "20" {
		t.Fatal(q)
	}
	for _, bad := range []string{`{}`, `{"code":0,"data":null,"total":0,"page":1,"page_size":20}`, `{"code":403,"data":[],"total":0,"page":1,"page_size":20}`} {
		if _, err := decodeMarketCatalog([]byte(bad), ""); err == nil {
			t.Fatal("missing catalog accepted")
		}
	}
}
func TestMarketCatalogLive(t *testing.T) {
	base := os.Getenv("TP_MARKET_TEST_URL")
	if base == "" {
		t.Skip("set TP_MARKET_TEST_URL to a populated HTTPS Horizon instance")
	}
	list, err := readMarketCatalog(context.Background(), base, "", url.Values{"page": {"1"}, "page_size": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	items := list["list"].([]json.RawMessage)
	var first struct{ ID string }
	if len(items) != 1 || json.Unmarshal(items[0], &first) != nil || first.ID == "" {
		t.Fatal("missing item")
	}
	detail, err := readMarketCatalog(context.Background(), base, first.ID, nil)
	if err != nil || detail["versions"] == nil {
		t.Fatal("missing detail", err)
	}
}

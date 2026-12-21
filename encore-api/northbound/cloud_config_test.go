package northbound

import "testing"

func TestCloudCatalog(t *testing.T) {
	t.Setenv("NB_CONNECTORS", "")
	for _, name := range []string{"ONENET", "ALIYUN_IOT", "CTWING"} {
		t.Setenv("NB_"+name+"_PLUGIN_ENDPOINT", "http://sidecar")
		t.Setenv("NB_"+name+"_PLUGIN_TOKEN", "")
	}
	if len(loadConnectors()) != 2 {
		t.Fatal("unconfigured cloud connector exposed")
	}
	for _, name := range []string{"ONENET", "ALIYUN_IOT", "CTWING"} {
		t.Setenv("NB_"+name+"_PLUGIN_TOKEN", "test")
	}
	got := loadConnectors()
	if len(got) != 5 {
		t.Fatal("missing connector")
	}
	for i, id := range []string{"onenet", "aliyun-iot", "ctwing"} {
		c := got[i+2]
		if c.ID != "io.thingspanel.sink."+id || c.Version != "1.0.0" || c.Token != "test" {
			t.Fatal(id)
		}
	}
	t.Setenv("NB_CONNECTORS", "[]")
	if len(loadConnectors()) != 0 {
		t.Fatal("explicit operator config overridden")
	}
}

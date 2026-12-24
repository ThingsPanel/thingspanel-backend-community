package main

import (
	"github.com/spf13/viper"
	"testing"
)

func TestWorkerContract(t *testing.T) {
	v := viper.New()
	for _, key := range []string{"broker", "broker_cell", "broker_instance", "client_id", "user", "pass"} {
		v.Set("mqtt."+key, "fixture")
	}
	v.Set("uplink.enable", true)
	v.Set("mqtt.input_profile", "ingress_v1")
	v.Set("mqtt.target_scoped_publisher", true)
	if err := validate(v); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]any{"mqtt.input_profile": "legacy", "mqtt.enable_shared_subscription": true, "mqtt.client_id": "", "mqtt.pass": " ", "mqtt.broker_cell": "", "mqtt.target_scoped_publisher": false, "uplink.enable": false, "relational.driver": "mysql"} {
		t.Run(key, func(t *testing.T) {
			invalid := viper.New()
			for _, k := range v.AllKeys() {
				invalid.Set(k, v.Get(k))
			}
			invalid.Set(key, value)
			if validate(invalid) == nil {
				t.Fatal("accepted incompatible worker configuration")
			}
		})
	}
}

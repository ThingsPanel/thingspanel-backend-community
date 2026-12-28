package mqttadapter

import (
	"encoding/json"
	"errors"
	"github.com/spf13/viper"
)

func decodeCommandAckPayload(body []byte) ([]byte, string, error) {
	var envelope struct {
		DeviceID string `json:"device_id"`
		Values   []byte `json:"values"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, "", err
	}
	response := body
	if len(envelope.Values) > 0 {
		response = envelope.Values
	}
	var ack struct {
		Result *int `json:"result"`
	}
	if err := json.Unmarshal(response, &ack); err != nil {
		return nil, "", err
	}
	if ack.Result == nil || (*ack.Result != 0 && *ack.Result != 1) {
		return nil, "", errors.New("command ACK result must be 0 or 1")
	}
	return response, envelope.DeviceID, nil
}

func genSharedTopic(topic string) string {
	if !viper.GetBool("mqtt.enable_shared_subscription") {
		return topic
	}
	group := viper.GetString("mqtt.shared_subscription_group")
	if group == "" {
		group = "mygroup"
	}
	return "$share/" + group + "/" + topic
}

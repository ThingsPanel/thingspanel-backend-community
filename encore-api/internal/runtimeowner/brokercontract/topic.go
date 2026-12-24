package brokercontract

import (
	"errors"
	"strings"
	"unicode/utf8"
)

const MaxWireTopicBytes = 65535

var ErrInvalidTopic = errors.New("invalid topic")

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}
func ValidatePublishTopic(topic string) error {
	if topic == "" || len(topic) > MaxWireTopicBytes || !utf8.ValidString(topic) || hasControl(topic) || strings.ContainsAny(topic, "+#") {
		return ErrInvalidTopic
	}
	return nil
}
func ValidateSubscribeFilter(filter string) error {
	if filter == "" || len(filter) > MaxWireTopicBytes || !utf8.ValidString(filter) || hasControl(filter) {
		return ErrInvalidTopic
	}
	levels := strings.Split(filter, "/")
	for i, l := range levels {
		if strings.Contains(l, "#") && !(l == "#" && i == len(levels)-1) {
			return ErrInvalidTopic
		}
		if strings.Contains(l, "+") && l != "+" {
			return ErrInvalidTopic
		}
	}
	return nil
}
func IsInternalResource(resource string) bool {
	return resource == "tp-internal" || strings.HasPrefix(resource, "tp-internal/") || strings.HasPrefix(resource, "$tp")
}

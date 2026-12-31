package domain

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/rules"
)

type ParamType = rules.ParamType
type Param = rules.Param
type ParamError = rules.ParamError

const ParamString = rules.ParamString
const ParamNumber = rules.ParamNumber
const ParamDuration = rules.ParamDuration
const ParamBool = rules.ParamBool

func (d *Definition) Defaults() map[string]string { return rules.Defaults(d.Params) }
func (d *Definition) Values(overrides map[string]string) (map[string]string, error) {
	return rules.Values(d.Params, overrides)
}
func (d *Definition) HasParams() bool { return len(d.Params) > 0 }
func Materialize(def Definition, overrides map[string]string) (Definition, error) {
	return rules.Materialize(def, def.Params, overrides)
}
func Substitute(raw []byte, values map[string]string) ([]byte, error) {
	return rules.Substitute(raw, values)
}
func Placeholders(raw []byte) []string { return rules.Placeholders(raw) }
func validateParams(d *Definition, add func(field, code, msg string)) {
	rules.ValidateParams(d, d.Params, add)
}

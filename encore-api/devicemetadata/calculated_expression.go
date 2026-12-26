package devicemetadata

import (
	"maps"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Expressions use positional variables only. A user-defined field identifier is
// never executable syntax, including when it contains punctuation or Unicode.
const calcNumber = `(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?`

var calcNumericPrefix = regexp.MustCompile("^" + calcNumber)
var calcConversion = regexp.MustCompile("^A\\*[+-]?" + calcNumber + "(?:[+-]" + calcNumber + ")?$")

type calcNode struct {
	op          byte
	constant    float64
	left, right *calcNode
	// nil represents a literal scale or offset with no implied unit.
	dimension map[string]int
}
type calcParser struct {
	text       string
	inputs     []CalcInput
	used       uint32
	operations int
}

func calcUnit(s string) string {
	switch strings.TrimSpace(s) {
	case "℃", "°C":
		return "°C"
	case "℉", "°F":
		return "°F"
	default:
		return strings.TrimSpace(s)
	}
}

func validateCalculation(d CalcDefinition) error {
	_, err := compileCalculation(d)
	return err
}

func compileCalculation(d CalcDefinition) (*calcNode, error) {
	if len(d.Expression) > 512 || len(d.Inputs) < 1 || len(d.Inputs) > 16 {
		return nil, invalidGroupQuery("公式最多 512 字节，需要 1 至 16 个输入")
	}
	expr := strings.Join(strings.Fields(d.Expression), "")
	switch d.Operation {
	case "difference", "temperature_delta", "ratio":
		if len(d.Inputs) != 2 || calcUnit(d.Inputs[0].Unit) != calcUnit(d.Inputs[1].Unit) {
			return nil, invalidGroupQuery("两项输入的单位必须一致，请先换算")
		}
		if d.Operation == "ratio" {
			if expr != "A/B*100" || d.Unit != "%" {
				return nil, invalidGroupQuery("比率应为 A/B*100，单位为 %")
			}
		} else {
			u := calcUnit(d.Inputs[0].Unit)
			if expr != "A-B" || calcUnit(d.Unit) != u {
				return nil, invalidGroupQuery("差值应为 A-B，结果与输入同单位")
			}
			if d.Operation == "temperature_delta" && u != "°C" && u != "°F" && u != "K" {
				return nil, invalidGroupQuery("温差需要相同的温度单位")
			}
		}
	case "dc_power":
		if len(d.Inputs) != 2 || expr != "A*B/1000" || d.Unit != "kW" || d.Inputs[0].Unit != "V" || d.Inputs[1].Unit != "A" {
			return nil, invalidGroupQuery("直流功率需要电压 V、电流 A，按 A*B/1000 换算为 kW")
		}
	case "conversion":
		if len(d.Inputs) != 1 || !calcConversion.MatchString(expr) || strings.TrimSpace(d.Unit) == "" {
			return nil, invalidGroupQuery("换算需要 A*系数（可加减偏移量）及目标单位")
		}
	case "custom":
	default:
		return nil, invalidGroupQuery("不支持的计算类型")
	}
	p := calcParser{text: d.Expression, inputs: d.Inputs}
	node, err := p.parse(0, 0)
	if err != nil {
		return nil, err
	}
	if p.rest() != "" {
		return nil, invalidGroupQuery("公式多出字符或缺少运算符")
	}
	if p.used != (1<<len(d.Inputs))-1 {
		return nil, invalidGroupQuery("请在公式中使用每个已选输入")
	}
	// A bare quotient carries the units of its operands. If a scale factor is
	// present the user declares the converted unit; arbitrary units are not
	// silently mapped to a different scale.
	if d.Operation == "custom" && node.op == '/' && node.left.op >= 'A' && node.right.op >= 'A' {
		numerator := calcUnit(d.Inputs[node.left.op-'A'].Unit)
		denominator := calcUnit(d.Inputs[node.right.op-'A'].Unit)
		if numerator != "" && denominator != "" && numerator != denominator {
			expected := numerator + "/" + denominator
			compact := func(unit string) string { return strings.Join(strings.Fields(unit), "") }
			if compact(d.Unit) != compact(expected) {
				return nil, invalidGroupQuery("直接相除的单位应为 " + expected + "，更换单位请在公式中加入换算系数")
			}
		}
	}
	return node, nil
}
func (p *calcParser) rest() string {
	p.text = strings.TrimLeft(p.text, " \t\n\r")
	return p.text
}
func (p *calcParser) parse(precedence, depth int) (*calcNode, error) {
	if depth > 16 || p.operations > 64 {
		return nil, invalidGroupQuery("公式嵌套超过 16 层或运算超过 64 次")
	}
	if p.rest() == "" {
		return nil, invalidGroupQuery("公式缺少输入或数字")
	}
	c := p.text[0]
	n := &calcNode{op: c}
	switch {
	case c == '(':
		p.text = p.text[1:]
		sub, err := p.parse(0, depth+1)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(p.rest(), ")") {
			return nil, invalidGroupQuery("公式缺少右括号")
		}
		p.text = p.text[1:]
		n = sub
	case c == '+' || c == '-':
		p.text = p.text[1:]
		p.operations++
		sub, err := p.parse(3, depth+1)
		if err != nil {
			return nil, err
		}
		n.left = &calcNode{}
		n.right = sub
		n.dimension = sub.dimension
	case c >= 'A' && int(c-'A') < len(p.inputs):
		p.text = p.text[1:]
		p.used |= 1 << (c - 'A')
		n.dimension = map[string]int{calcUnit(p.inputs[c-'A'].Unit): 1}
	default:
		literal := calcNumericPrefix.FindString(p.text)
		value, err := strconv.ParseFloat(literal, 64)
		if err != nil {
			return nil, invalidGroupQuery("仅支持已绑定的 A 至 P、有限数字、括号和四则运算")
		}
		n.op = 0
		n.constant = value
		p.text = p.text[len(literal):]
	}
	for p.rest() != "" {
		op := p.text[0]
		priority := 0
		switch op {
		case '+', '-':
			priority = 1
		case '*', '/':
			priority = 2
		}
		if priority <= precedence {
			break
		}
		p.operations++
		p.text = p.text[1:]
		right, err := p.parse(priority, depth)
		if err != nil {
			return nil, err
		}
		dim := n.dimension
		if op == '+' || op == '-' {
			if dim != nil && right.dimension != nil && !maps.Equal(dim, right.dimension) {
				return nil, invalidGroupQuery("加减两侧的单位不一致")
			}
			if dim == nil {
				dim = right.dimension
			}
		} else if right.dimension != nil {
			dim = maps.Clone(dim)
			if dim == nil {
				dim = map[string]int{}
			}
			for unit, exp := range right.dimension {
				if op == '/' {
					exp = -exp
				}
				dim[unit] += exp
				if dim[unit] == 0 {
					delete(dim, unit)
				}
			}
		}
		n = &calcNode{op: op, left: n, right: right, dimension: dim}
	}
	return n, nil
}

func (n *calcNode) evaluate(values []*float64) (float64, string) {
	if n.op == 0 {
		return n.constant, ""
	}
	if n.op >= 'A' {
		return *values[n.op-'A'], ""
	}
	a, reason := n.left.evaluate(values)
	if reason != "" {
		return 0, reason
	}
	b, reason := n.right.evaluate(values)
	if reason != "" {
		return 0, reason
	}
	var v float64
	switch n.op {
	case '+':
		v = a + b
	case '-':
		v = a - b
	case '*':
		v = a * b
	case '/':
		if b == 0 {
			return 0, "分母为 0，请检查输入值"
		}
		v = a / b
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, "结果超出数值范围"
	}
	return v, ""
}

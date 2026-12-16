package calc

import "strings"

// Design is an optional Context interface that answers FileMaker design
// functions (FieldNames, LayoutNames, ScriptNames, ValueListNames, TableNames).
// Contexts that do not implement it answer empty text.
type Design interface {
	FieldNames(fileName, layoutName string) ([]string, error)
	LayoutNames(fileName string) ([]string, error)
	ScriptNames(fileName string) ([]string, error)
	ValueListNames(fileName string) ([]string, error)
	TableNames(fileName string) ([]string, error)
}

func designFunctions() map[string]function {
	joinList := func(names []string, err error) (value, error) {
		if err != nil || len(names) == 0 {
			return empty, err
		}
		return textValue(strings.Join(names, pilcrow)), nil
	}
	return map[string]function{
		"FIELDNAMES": fixed(2, func(ev *evaluator, _ callNode, a []value) (value, error) {
			d, ok := ev.ctx.(Design)
			if !ok {
				return empty, nil
			}
			names, err := d.FieldNames(a[0].asText(ev.loc), a[1].asText(ev.loc))
			return joinList(names, err)
		}),
		"LAYOUTNAMES": fixed(1, func(ev *evaluator, _ callNode, a []value) (value, error) {
			d, ok := ev.ctx.(Design)
			if !ok {
				return empty, nil
			}
			names, err := d.LayoutNames(a[0].asText(ev.loc))
			return joinList(names, err)
		}),
		"SCRIPTNAMES": fixed(1, func(ev *evaluator, _ callNode, a []value) (value, error) {
			d, ok := ev.ctx.(Design)
			if !ok {
				return empty, nil
			}
			names, err := d.ScriptNames(a[0].asText(ev.loc))
			return joinList(names, err)
		}),
		"VALUELISTNAMES": fixed(1, func(ev *evaluator, _ callNode, a []value) (value, error) {
			d, ok := ev.ctx.(Design)
			if !ok {
				return empty, nil
			}
			names, err := d.ValueListNames(a[0].asText(ev.loc))
			return joinList(names, err)
		}),
		"TABLENAMES": fixed(1, func(ev *evaluator, _ callNode, a []value) (value, error) {
			d, ok := ev.ctx.(Design)
			if !ok {
				return empty, nil
			}
			names, err := d.TableNames(a[0].asText(ev.loc))
			return joinList(names, err)
		}),
	}
}

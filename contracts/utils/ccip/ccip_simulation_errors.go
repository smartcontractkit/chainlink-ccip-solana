package ccip

import "math"

// ParseInstructionError returns the instruction index, custom code, and whether the input is valid.
// A zero custom code means no custom code.
func ParseInstructionError(simErr any) (index int, customCode uint32, ok bool) {
	errMap, ok := simErr.(map[string]any)
	if !ok {
		return 0, 0, false
	}
	failed, ok := errMap["InstructionError"].([]any)
	if !ok || len(failed) != 2 {
		return 0, 0, false
	}
	indexFloat, ok := failed[0].(float64)
	if !ok {
		return 0, 0, false
	}
	details, _ := failed[1].(map[string]any)
	code, _ := details["Custom"].(float64)
	if code < 0 || code > math.MaxUint32 {
		return int(indexFloat), 0, true
	}
	return int(indexFloat), uint32(code), true
}

package ccip

// IsRequestedFinalityNotAllowedError reports whether the simulation returned error 9046.
func IsRequestedFinalityNotAllowedError(simErr any) bool {
	_, code, ok := ParseInstructionError(simErr)
	return ok && code == RequestedFinalityNotAllowed_CcipOfframpError.Code()
}

// ParseInstructionError returns the instruction index, custom code, and whether the input is valid.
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
	return int(indexFloat), uint32(code), true
}

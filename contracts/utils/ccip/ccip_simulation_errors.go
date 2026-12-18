package ccip

// Anchor error 9046: 6000 base + 3000 enum offset + RequestedFinalityNotAllowed variant 46.
const requestedFinalityNotAllowedErrorCode = 9046

// IsRequestedFinalityNotAllowedError reports whether the simulation returned error 9046.
func IsRequestedFinalityNotAllowedError(simErr any) bool {
	return customErrorCode(simErr) == requestedFinalityNotAllowedErrorCode
}

// Decode {"InstructionError":[ix,{"Custom":code}]}; unknown shapes return 0.
func customErrorCode(simErr any) uint64 {
	errMap, ok := simErr.(map[string]any)
	if !ok {
		return 0
	}
	failed, ok := errMap["InstructionError"].([]any)
	if !ok || len(failed) != 2 {
		return 0
	}
	details, ok := failed[1].(map[string]any)
	if !ok {
		return 0
	}
	code, ok := details["Custom"].(float64)
	if !ok {
		return 0
	}
	return uint64(code)
}

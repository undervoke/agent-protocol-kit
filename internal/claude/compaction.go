package claude

// PercentVariable makes Claude Code start to compact earlier than by itself.
const PercentVariable = "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"

// margin is how far below the room for the input Claude Code starts by itself.
// PercentVariable counts from that room, which is the window less the room for
// the summary. Measured on 2.1.358, and not in its documentation.
const margin = 13000

// Reserve is what Claude Code keeps free below its window by itself: 20000
// tokens for the summary, or the longest answer of the model where that is
// shorter, and the margin.
const Reserve = 20000 + margin

// StartsAt is where Claude Code starts to compact with a value of
// PercentVariable, when it would start at latest by itself. It ignores one that
// is not above 0 and up to 100.
func StartsAt(latest int, percent float64) int {
	if percent <= 0 || percent > 100 {
		return latest
	}
	return min(latest, int(float64(latest+margin)*percent/100))
}

// Percent is the highest whole percent that starts no later than at start, and at
// least 1.
func Percent(latest, start int) int {
	return max(start*100/(latest+margin), 1)
}

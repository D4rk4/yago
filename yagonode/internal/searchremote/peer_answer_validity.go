package searchremote

import "github.com/D4rk4/yago/yagonode/internal/searchcore"

func peerAnswerInvalid(req searchcore.Request, result peerSearchResult, verifiedRows int) bool {
	return result.responseIncomplete ||
		(!result.resourcesTruncated &&
			result.response.Count > len(result.response.Resources)) ||
		verifiedRows < len(cappedPeerRows(result.response.Resources, req.Offset+req.Limit))
}

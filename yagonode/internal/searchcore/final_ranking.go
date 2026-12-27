package searchcore

func FinalizeRanking(response Response, request Request) Response {
	response = responseSatisfyingDomainConstraints(request, response)
	original := len(response.Results)
	response.Results = DiversifyResults(response.Results, request)
	if response.Availability.TotalLowerBound || len(response.Results) < original {
		if response.Availability.TotalLowerBound || response.TotalResults > original {
			response.Availability.TotalLowerBound = true
			response.Availability.Exhausted = false
		}
		response.TotalResults = len(response.Results)
		response.Availability.Materialized = len(response.Results)
	}
	OrderByDateWhenRequested(response.Results, request)
	response.Results = offsetResults(response.Results, request.Offset, rankingResultLimit(request))
	finalizeRankingPayload(response.Results, request.Explain)
	response.Request = request

	return response
}

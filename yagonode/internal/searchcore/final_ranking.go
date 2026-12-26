package searchcore

func FinalizeRanking(response Response, request Request) Response {
	response = responseSatisfyingDomainConstraints(request, response)
	response.Results = DiversifyResults(response.Results, request)
	OrderByDateWhenRequested(response.Results, request)
	response.Results = offsetResults(response.Results, request.Offset, rankingResultLimit(request))
	finalizeRankingPayload(response.Results, request.Explain)
	response.Request = request

	return response
}

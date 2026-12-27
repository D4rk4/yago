package rankfit

func (m LinearLambdaRankModel) WithNeutralMissingEvidence() LinearLambdaRankModel {
	m.missingPolicy = missingEvidenceNeutral

	return m
}

func (m HistogramLambdaMARTModel) WithNeutralMissingEvidence() HistogramLambdaMARTModel {
	m.missingPolicy = missingEvidenceNeutral

	return m
}

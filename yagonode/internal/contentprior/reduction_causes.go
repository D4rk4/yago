package contentprior

func ReductionCauses(evidence Evidence) []string {
	if !evidence.Known {
		return nil
	}
	var causes []string
	if functionWordsReduceQuality(evidence) {
		causes = append(causes, "function-words")
	}
	if evidence.FunctionWordFraction > 0 && evidence.RepetitionFraction < 1 {
		if evidence.SymbolFraction > 0 {
			causes = append(causes, "symbols")
		}
		if evidence.AlphabeticFraction < idealAlphabeticFraction {
			causes = append(causes, "alphabetic")
		}
	}
	if repetitionReducesQuality(evidence) {
		causes = append(causes, "repetition")
	}
	return causes
}

func functionWordsReduceQuality(evidence Evidence) bool {
	return evidence.FunctionWordFraction < idealFunctionFraction &&
		evidence.RepetitionFraction < 1 &&
		(evidence.SymbolFraction < maxSymbolFraction || evidence.AlphabeticFraction > 0)
}

func repetitionReducesQuality(evidence Evidence) bool {
	return evidence.FunctionWordFraction > 0 && evidence.RepetitionFraction > 0 &&
		(evidence.SymbolFraction < maxSymbolFraction || evidence.AlphabeticFraction > 0)
}

package yagonode

import "github.com/D4rk4/yago/yagonode/internal/documentstore"

const corpusSignalRefreshUnchangedMessage = "corpus signal refresh skipped for unchanged corpus"

type corpusSignalScannedInput struct {
	generation uint64
	recorded   bool
}

func (s corpusSignalScannedInput) matches(generation uint64, known bool) bool {
	return known && s.recorded && s.generation == generation
}

func corpusSignalInputGeneration(documents documentstore.StoredDocuments) (uint64, bool) {
	generations, ok := documents.(documentstore.StoredDocumentWriteGenerations)
	if !ok {
		return 0, false
	}

	return generations.StoredDocumentWriteGeneration(), true
}

package tavilyapi

import (
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func selectedResponseText(
	req SearchRequest,
	coreReq searchcore.Request,
	result searchcore.Result,
	doc documentstore.Document,
) (string, string) {
	title, content := result.Title, result.Snippet
	if result.FromPeer() && documentstore.DocumentOrigin(doc) == documentstore.ContentOriginPeer {
		return title, content
	}
	if !storedTextSatisfiesQuery(coreReq, doc) {
		return title, content
	}
	if doc.Title != "" {
		title = doc.Title
	}
	if doc.ExtractedText != "" {
		content = documentContent(req, coreReq, doc)
	}
	return title, content
}

func storedTextSatisfiesQuery(coreReq searchcore.Request, doc documentstore.Document) bool {
	return searchcore.TextSatisfiesQueryConditions(
		coreReq, documentstore.DocumentTextFields(doc),
	)
}

package yagopdf

func pdfPageText(body []byte, quota *pdfDecodeQuota, textLimit int) string {
	lookup := newPDFObjectLookup(body)
	fonts := newPDFFontResources(lookup, quota)
	text := newPDFTextCollector(textLimit)
	text.abandoned = quota.abandoned
	streams := pdfPageDescriptionStreamsFromLookup(body, lookup)
	for len(streams) > 0 && !quota.exhausted() && !text.complete() {
		tables := fonts.tables(streams[0].resources)
		if streams[0].scope == "" {
			tables = fonts.documentTables(body)
		}
		end := pdfContentScopeEnd(streams)
		newPDFTextInterpreter(text, tables).readJoined(streams[:end], quota)
		streams = streams[end:]
	}
	return text.String()
}

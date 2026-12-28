package documentstore

func DocumentTextFields(doc Document) []string {
	fields := make([]string, 0, 2+len(doc.Headings)+len(doc.Inlinks))
	fields = append(fields, doc.Title, doc.ExtractedText)
	fields = append(fields, doc.Headings...)
	for _, anchor := range doc.Inlinks {
		fields = append(fields, anchor.Text)
	}

	return fields
}

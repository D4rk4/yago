package documentstore

func ValidateDocumentLineageURL(url string) error {
	_, err := canonicalDocumentLineageURLs([]string{url})

	return err
}

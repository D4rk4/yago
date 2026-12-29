package yagopdf

func pdfContentScopeEnd(streams []pdfEncodedStream) int {
	end := 1
	for streams[0].scope != "" && end < len(streams) && streams[end].scope == streams[0].scope {
		end++
	}

	return end
}

func (p *pdfTextInterpreter) readJoined(streams []pdfEncodedStream, quota *pdfDecodeQuota) {
	var content []byte
	for _, stream := range streams {
		decoded, ok := quota.decode(stream)
		if !ok {
			p.read(content)
			content = content[:0]

			continue
		}
		content = append(append(content, decoded...), '\n')
	}
	p.read(content)
}

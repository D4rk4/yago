package yagonode

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/contentquality"
)

type qualityExample struct{ name, text string }

func middleBandSpamExamples() []qualityExample {
	var doorway, navigation strings.Builder
	for index := range 12 {
		fmt.Fprintf(&doorway, "The service is available for district %d today. ", index)
	}
	for range 6 {
		navigation.WriteString("Home catalog offers account delivery support. ")
	}
	navigation.WriteString("This document records one minor adjustment to the schedule.")
	return []qualityExample{
		{"doorway template", doorway.String()},
		{
			"keywords with function words",
			strings.Repeat(
				"the vector and the matrix and the tensor in the system ",
				6,
			) + "A guide explains calibration and reports measured voltage.",
		},
		{"navigation with little content", navigation.String()},
		{
			"mixed repeated page",
			strings.Repeat(
				"The valve pressure is stable and the sensor is ready. ",
				5,
			) + "A technician checks the circuit before the next test. " +
				"Each measurement includes a timestamp and an independent reading from another calibrated instrument.",
		},
	}
}

func middleBandUsefulExamples() []qualityExample {
	return []qualityExample{
		{
			"timeline",
			"In January the station opened for regular service. In February the station opened a second platform. In March the station opened a new entrance. In April the station opened the western access route.",
		},
		{
			"SQL table",
			"The SELECT keyword reads rows from a table. The INSERT keyword adds rows to a table. The UPDATE keyword changes rows in a table. The DELETE keyword removes rows from a table.",
		},
		{
			"changelog",
			"The release fixes the network timeout on startup. The release fixes the profile editor on Linux. The release fixes the queue display on restart. The release fixes the index count on recovery.",
		},
		{
			"statistics table",
			"The annual mean for the northern region is 42 units. The annual mean for the southern region is 37 units. The annual mean for the eastern region is 31 units. The annual mean for the western region is 48 units.",
		},
		{
			"station measurements",
			"Station A records a steady pressure of 31 units. Station B records a steady pressure of 33 units. " +
				"Station C records a steady pressure of 34 units. Station D records a steady pressure of 38 units. " +
				"Station E records a steady pressure of 41 units. Station F records a steady pressure of 44 units. " +
				"Station G records a steady pressure of 47 units. Station H records a steady pressure of 52 units.",
		},
		{
			"equipment inspection",
			"The inspector checked the northern valve on Monday. The inspector checked the southern valve on Tuesday. " +
				"The inspector checked the western valve on Wednesday. The inspector checked the eastern valve on Thursday. " +
				"Each inspection measured leakage and recorded the temperature. A technician replaced one seal after the reading. " +
				"The maintenance team reviewed the results and scheduled another examination for the following month.",
		},
	}
}

func TestMiddleBandRepetitionIsSoftEvidence(t *testing.T) {
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	for group, examples := range map[string][]qualityExample{
		"spam": middleBandSpamExamples(), "useful": middleBandUsefulExamples(),
	} {
		for index, example := range examples {
			t.Run(group+"/"+example.name, func(t *testing.T) {
				assertMiddleBandQuality(t, node, group, index, example)
			})
		}
	}
}

func assertMiddleBandQuality(
	t *testing.T,
	node *qualityIntakeNode,
	group string,
	index int,
	example qualityExample,
) {
	t.Helper()
	url := fmt.Sprintf("https://example.org/%s/%d", group, index)
	rule := contentquality.RejectionRule(example.text)
	outcome := node.submit(t, qualityPage(url, example.name, example.text))
	if group == "useful" && rule != "" {
		t.Fatalf("useful structured page refused by %q", rule)
	}
	if rule != "" {
		if outcome != rule {
			t.Fatalf("outcome = %q, want refusal %q", outcome, rule)
		}
		t.Logf("group=%s case=%s rule=%s", group, example.name, rule)
		return
	}
	if outcome != "admitted" {
		t.Fatalf("outcome = %q, want admission", outcome)
	}
	document, found, err := node.directory.Document(t.Context(), url)
	if err != nil || !found {
		t.Fatalf("stored = %t, error = %v", found, err)
	}
	evidence := document.ContentQuality
	if group == "spam" && (!evidence.Known || evidence.Score >= 1) {
		t.Fatalf("admitted repetition did not lower quality: %#v", evidence)
	}
	t.Logf("group=%s case=%s rule=%s known=%t quality=%.6f",
		group, example.name, rule, evidence.Known, evidence.Score)
}

func TestShortRepeatedBlockWithMissedPeriodIsNeutral(t *testing.T) {
	text := "a a a a bb " + strings.Repeat("a a a bb ", 3)
	if rule := contentquality.RejectionRule(text); rule != "" {
		t.Fatalf("rejection rule = %q, want admission", rule)
	}
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	url := "https://example.org/short-repeated-block"
	if outcome := node.submit(t, qualityPage(url, "", text)); outcome != "admitted" {
		t.Fatalf("outcome = %q, want admission", outcome)
	}
	document, found, err := node.directory.Document(t.Context(), url)
	if err != nil || !found || document.ContentQuality.Known || document.ContentQuality.Score != 0 {
		t.Fatalf("quality = %#v, found = %t, error = %v", document.ContentQuality, found, err)
	}
	if len(node.observer.demotions) != 0 {
		t.Fatalf("reduction causes = %v, want none", node.observer.demotions)
	}
}

func TestLongRepeatedBlockWithMissedPeriodLowersQuality(t *testing.T) {
	text := strings.Repeat("a a a a a bb ", 10)
	if rule := contentquality.RejectionRule(text); rule != "" {
		t.Fatalf("rejection rule = %q, want admission", rule)
	}
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	url := "https://example.org/long-repeated-block"
	if outcome := node.submit(t, qualityPage(url, "", text)); outcome != "admitted" {
		t.Fatalf("outcome = %q, want admission", outcome)
	}
	document, found, err := node.directory.Document(t.Context(), url)
	if err != nil || !found || !document.ContentQuality.Known ||
		math.Abs(document.ContentQuality.Score-(-23.0/35.0)) > 1e-12 {
		t.Fatalf("quality = %#v, found = %t, error = %v", document.ContentQuality, found, err)
	}
	if len(node.observer.demotions) != 1 || node.observer.demotions[0] != "repetition" {
		t.Fatalf("reduction causes = %v, want repetition", node.observer.demotions)
	}
}

func TestUnrepeatedTextKeepsBaselineQuality(t *testing.T) {
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	text := "the cat and dog are in the house and sun bright alpha beta gamma delta epsilon zeta eta theta iota"
	url := "https://example.org/unrepeated"
	if got := node.submit(t, qualityPage(url, "", text)); got != "admitted" {
		t.Fatalf("outcome = %q", got)
	}
	document, found, err := node.directory.Document(t.Context(), url)
	if err != nil || !found || document.ContentQuality.Score != 1 {
		t.Fatalf("quality = %#v, found = %t, error = %v", document.ContentQuality, found, err)
	}
}

package yagonode

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

type qualityOutcomeReceiver struct {
	receipt documentstore.Receipt
	err     error
}

func (r *qualityOutcomeReceiver) Receive(
	context.Context, []documentstore.Document,
) (documentstore.Receipt, error) {
	return r.receipt, r.err
}

func TestQualityOutcomesCountOnlyCompletedAdmissionsAndRefusals(t *testing.T) {
	node := openQualityIntakeNode(t)
	receiver := &qualityOutcomeReceiver{}
	node.start(t, receiver)
	deliver := func(text string, fail, rejected bool) {
		t.Helper()
		receiver.err = nil
		if fail {
			receiver.err = context.Canceled
		}
		receiver.receipt = documentstore.Receipt{}
		if rejected {
			receiver.receipt.Rejected = 1
		}
		node.submit(t, qualityPage("https://example.org/page", "", text))
	}
	technical := "linux kernel driver module compile firmware bootloader chipset router firewall gateway payload buffer register opcode syscall mmap vector matrix tensor"
	repeated := strings.Repeat("The valve pressure is stable and the sensor is ready. ", 5) +
		"A technician checks the circuit before the next test. " +
		"Each measurement includes a timestamp and an independent reading from another calibrated instrument."
	deliver("", false, false)
	deliver(technical, true, false)
	deliver(technical, false, true)
	deliver(technical, false, false)
	deliver(repeated, false, false)
	deliver("A short reference note.", false, false)
	if !reflect.DeepEqual(node.observer.refusals, []string{"empty"}) ||
		!reflect.DeepEqual(node.observer.demotions, []string{"function-words", "repetition"}) {
		t.Fatalf("refusals = %v, demotions = %v", node.observer.refusals, node.observer.demotions)
	}
}

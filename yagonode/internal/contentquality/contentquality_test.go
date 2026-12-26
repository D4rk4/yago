package contentquality

import (
	"fmt"
	"strings"
	"testing"
)

const naturalParagraph = "Адаптивный краулер измеряет отклик сервера и расширяет " +
	"паузу между запросами, когда получает сигнал о перегрузке. Поисковый узел " +
	"хранит собранные документы в шардированном хранилище, а индекс объединяет " +
	"локальные результаты с ответами удалённых пиров через слияние по обратному " +
	"рангу. Канонизация адресов убирает следящие параметры, сортирует остальные " +
	"и склеивает сессионные варианты одной страницы. Вежливый обход бережёт " +
	"чужие мощности, восстанавливая темп постепенно после каждого успешного " +
	"запроса. Качество текста проверяется детерминированными правилами, чтобы " +
	"зеркала, генерированный спам и пустые страницы не попадали в общий индекс " +
	"сети. Оператор может отключить проверку в консоли администратора, если " +
	"его корпус состоит из необычных, но ценных технических материалов."

func TestRejectionRuleAcceptsNaturalText(t *testing.T) {
	if rule := RejectionRule(naturalParagraph); rule != "" {
		t.Fatalf("natural text rejected by %q", rule)
	}
}

func TestRejectionRuleNamesEachViolation(t *testing.T) {
	cases := map[string]string{
		"empty":          " \n\t ",
		"lorem-ipsum":    "lorem ipsum dolor sit amet consectetur adipiscing elit",
		"repeated-ngram": strings.Repeat("это повторяющаяся пара ", 40),
	}
	for want, text := range cases {
		if got := RejectionRule(text); got != want {
			t.Fatalf("rule for %s fixture = %q", want, got)
		}
	}
}

func TestRejectionRuleAcceptsUniqueTechnicalWords(t *testing.T) {
	words := make([]string, 0, 60)
	for i := range 60 {
		words = append(words, fmt.Sprintf("термин%02d", i))
	}
	if got := RejectionRule(strings.Join(words, " ")); got != "" {
		t.Fatalf("unique technical text rule = %q", got)
	}
}

func TestRejectionRuleFlagsRepeatedLongGrams(t *testing.T) {
	phrase := "купите наш замечательный товар прямо сейчас по лучшей цене"
	text := strings.Repeat(phrase+" ", 50)
	if got := RejectionRule(text); got != "repeated-ngram" {
		t.Fatalf("repetition rule = %q", got)
	}
}

func TestDominantRepeatedSectionIsRefused(t *testing.T) {
	phrase := "купите наш замечательный товар прямо сейчас по лучшей цене"
	for _, text := range []string{
		naturalParagraph + " " + strings.Repeat(phrase+" ", 50),
		strings.Repeat(phrase+" ", 50) + naturalParagraph,
	} {
		if got := RejectionRule(text); got != "repeated-ngram" {
			t.Fatalf("dominant repeated section rule = %q", got)
		}
	}
}

func TestRejectionRuleAcceptsSmallRepeatedSection(t *testing.T) {
	phrase := "The lamp remains on until the door closes. "
	for _, text := range []string{
		naturalParagraph + " " + strings.Repeat(phrase, 4),
		strings.Repeat(phrase, 4) + naturalParagraph,
		naturalParagraph + " " + strings.Repeat(phrase, 2),
	} {
		if got := RejectionRule(text); got != "" {
			t.Fatalf("small repeated section refused by %q", got)
		}
	}
}

func TestRepeatedRunRequiresFourCopies(t *testing.T) {
	phrase := "copper washer ring "
	for _, tc := range []struct {
		copies int
		want   string
	}{
		{3, ""},
		{4, "repeated-ngram"},
	} {
		if got := RejectionRule(strings.Repeat(phrase, tc.copies)); got != tc.want {
			t.Fatalf("repetition rule for %d copies = %q, want %q", tc.copies, got, tc.want)
		}
	}
	if got := RejectionRule(strings.Repeat(phrase, 3) + "x y z"); got != "" {
		t.Fatalf("three copies with a footer refused by %q", got)
	}
	if got := RejectionRule(strings.Repeat("a b a c ", 4)); got != "repeated-ngram" {
		t.Fatalf("four copies with repeated terms rule = %q", got)
	}
}

func TestRepeatedRunRequiresMoreThanTwoThirds(t *testing.T) {
	for _, tc := range []struct {
		text string
		want string
	}{
		{strings.Repeat("aa ", 8) + "xxxxxxxx", ""},
		{strings.Repeat("aa ", 8) + "xxxxxxx", "repeated-ngram"},
		{"xxxx " + strings.Repeat("aa ", 8) + "yyyy", ""},
		{"xxxx " + strings.Repeat("aa ", 8) + "yyy", "repeated-ngram"},
	} {
		if got := RejectionRule(tc.text); got != tc.want {
			t.Fatalf("repetition rule = %q, want %q", got, tc.want)
		}
	}
}

func TestTextWithoutWordsIsEmpty(t *testing.T) {
	for _, text := range []string{"", " \t\n", "... — !!!", "∑ ∫ ∞ ± × ÷ ="} {
		if got := RejectionRule(text); got != "empty" {
			t.Fatalf("text without words rule = %q, want empty", got)
		}
	}
}

func TestRejectionRuleSkipsUnsegmentedScripts(t *testing.T) {
	japanese := strings.Repeat("東京は日本の首都であり、世界最大級の都市圏を形成している。", 4)
	if rule := RejectionRule(japanese); rule != "" {
		t.Fatalf("unsegmented-script text rejected by %q", rule)
	}
}

func TestKoreanTextRequiresRepetitionEvidence(t *testing.T) {
	words := make([]string, 0, 60)
	for i := range 60 {
		words = append(words, fmt.Sprintf("검색어%02d", i))
	}
	if got := RejectionRule(strings.Join(words, " ")); got != "" {
		t.Fatalf("unique Korean text rejected by %q", got)
	}
	if got := RejectionRule(strings.Repeat("검색어 문서 ", 10)); got != "repeated-ngram" {
		t.Fatalf("repeated Korean text rule = %q", got)
	}
}

func TestPlaceholderMentionPasses(t *testing.T) {
	mention := naturalParagraph + " The phrase lorem ipsum is standard filler copy."
	if got := RejectionRule(mention); got != "" {
		t.Fatalf("page about placeholder rejected by %q", got)
	}
}

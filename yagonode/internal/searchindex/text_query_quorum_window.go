package searchindex

type textQueryQuorumWindow struct {
	targetRequirements        []int
	requirementTargets        []int
	identifierRequirements    []bool
	requiredIdentifiers       int
	minimum                   int
	targetOccurrences         []int
	coveredRequirementTargets []int
	completeRequirements      int
	completeIdentifiers       int
}

func newTextQueryQuorumWindow(matcher *storedEvidenceMatcher) *textQueryQuorumWindow {
	requirements := len(matcher.rawRequirements)
	window := &textQueryQuorumWindow{
		targetRequirements:     make([]int, len(matcher.targets)),
		requirementTargets:     make([]int, requirements),
		identifierRequirements: make([]bool, requirements),
		requiredIdentifiers:    len(matcher.exactIdentifierRequirements),
		minimum: relaxedPassageQuorum(
			requirements,
			len(matcher.exactIdentifierRequirements),
		),
		targetOccurrences:         make([]int, len(matcher.targets)),
		coveredRequirementTargets: make([]int, requirements),
	}
	for index, target := range matcher.targets {
		window.targetRequirements[index] = target.rawRequirement
		window.requirementTargets[target.rawRequirement]++
	}
	for _, identifier := range matcher.exactIdentifierRequirements {
		window.identifierRequirements[identifier] = true
	}

	return window
}

func (w *textQueryQuorumWindow) enter(target int) {
	w.targetOccurrences[target]++
	if w.targetOccurrences[target] == 1 {
		w.changeCoverage(w.targetRequirements[target], 1)
	}
}

func (w *textQueryQuorumWindow) leave(target int) {
	w.targetOccurrences[target]--
	if w.targetOccurrences[target] == 0 {
		w.changeCoverage(w.targetRequirements[target], -1)
	}
}

func (w *textQueryQuorumWindow) changeCoverage(requirement int, change int) {
	wasComplete := w.requirementComplete(requirement)
	w.coveredRequirementTargets[requirement] += change
	if wasComplete == w.requirementComplete(requirement) {
		return
	}
	w.completeRequirements += change
	if w.identifierRequirements[requirement] {
		w.completeIdentifiers += change
	}
}

func (w *textQueryQuorumWindow) requirementComplete(requirement int) bool {
	return w.coveredRequirementTargets[requirement] == w.requirementTargets[requirement]
}

func (w *textQueryQuorumWindow) satisfied() bool {
	return w.minimum > 0 && w.completeRequirements >= w.minimum &&
		w.completeIdentifiers == w.requiredIdentifiers
}

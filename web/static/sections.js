// sections.js keeps each queue section folded or open as Kees left it. The queue is redrawn every 3 s, which
// would open them all again, so each redraw puts the saved state back. Done starts folded.
(() => {
	const foldedByDefault = { done: true };

	function savedFolds() {
		try {
			return JSON.parse(localStorage.getItem("folded-sections")) || {};
		} catch {
			return {};
		}
	}

	function isFolded(section) {
		const saved = savedFolds();
		return section in saved ? saved[section] : Boolean(foldedByDefault[section]);
	}

	function putFoldsBack(root) {
		for (const details of root.querySelectorAll("details[data-section]")) {
			details.open = !isFolded(details.dataset.section);
		}
	}

	document.addEventListener("toggle", (event) => {
		const details = event.target;
		if (!(details instanceof HTMLDetailsElement) || !details.dataset.section) return;
		const folds = { ...savedFolds(), [details.dataset.section]: !details.open };
		try {
			localStorage.setItem("folded-sections", JSON.stringify(folds));
		} catch {
			// A private window can't save: the folds last until the next redraw.
		}
	}, true);

	document.addEventListener("htmx:afterSwap", (event) => putFoldsBack(event.detail.target));
})();

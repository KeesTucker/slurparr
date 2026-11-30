// theme.js runs in <head> without defer, so a saved theme is set before the
// page draws. With nothing saved, the device's light or dark setting wins.
(() => {
	const savedTheme = localStorage.getItem("theme");
	if (savedTheme === "light" || savedTheme === "dark") {
		document.documentElement.dataset.theme = savedTheme;
	}

	function themeShownNow() {
		const chosenTheme = document.documentElement.dataset.theme;
		if (chosenTheme) return chosenTheme;
		const deviceIsDark = matchMedia("(prefers-color-scheme: dark)").matches;
		return deviceIsDark ? "dark" : "light";
	}

	document.addEventListener("click", (event) => {
		if (!event.target.closest(".theme-toggle")) return;
		const otherTheme = themeShownNow() === "dark" ? "light" : "dark";
		document.documentElement.dataset.theme = otherTheme;
		localStorage.setItem("theme", otherTheme);
	});
})();

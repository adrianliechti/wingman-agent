// Creates an element. Properties named on… are listeners, the rest are
// attributes; children are elements or text.
export function element(name, properties = {}, ...children) {
	const result = document.createElement(name);
	for (const [key, value] of Object.entries(properties)) {
		if (key.startsWith("on")) {
			result.addEventListener(key.slice(2), value);
		} else if (value === true) {
			result.setAttribute(key, "");
		} else if (value !== undefined && value !== null && value !== false) {
			result.setAttribute(key, value);
		}
	}
	result.append(...children.flat().filter((child) => child !== undefined && child !== null && child !== false));
	return result;
}

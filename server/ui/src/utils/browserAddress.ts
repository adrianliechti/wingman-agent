export function browserAddress(value: string) {
	const raw = value.trim();
	if (/^[a-z][\w+.-]*:\/\//i.test(raw)) return raw;
	const local = /^(localhost|\[::1\]|\d+\.\d+\.\d+\.\d+)([:/?#]|$)/i.test(raw);
	return (local ? "http://" : "https://") + raw;
}

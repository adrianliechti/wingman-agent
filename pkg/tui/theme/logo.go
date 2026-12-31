package theme

import "github.com/adrianliechti/go-cli/ansi"

// LogoLines is the plain WINGMAN wordmark; consumers color and center it.
var LogoLines = []string{
	"██╗    ██╗██╗███╗   ██╗ ██████╗ ███╗   ███╗ █████╗ ███╗   ██╗",
	"██║    ██║██║████╗  ██║██╔════╝ ████╗ ████║██╔══██╗████╗  ██║",
	"██║ █╗ ██║██║██╔██╗ ██║██║  ███╗██╔████╔██║███████║██╔██╗ ██║",
	"██║███╗██║██║██║╚██╗██║██║   ██║██║╚██╔╝██║██╔══██║██║╚██╗██║",
	"╚███╔███╔╝██║██║ ╚████║╚██████╔╝██║ ╚═╝ ██║██║  ██║██║ ╚████║",
	" ╚══╝╚══╝ ╚═╝╚═╝  ╚═══╝ ╚═════╝ ╚═╝     ╚═╝╚═╝  ╚═╝╚═╝  ╚═══╝",
}

// LogoColors are the wordmark's monochrome gradient stops from top highlight to
// bottom shadow.
var LogoColors = [...]ansi.Color{
	ansi.Hex("#e0e0e0"),
	ansi.Hex("#c8c8c8"),
	ansi.Hex("#b0b0b0"),
	ansi.Hex("#989898"),
	ansi.Hex("#808080"),
	ansi.Hex("#686868"),
}

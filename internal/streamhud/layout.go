package streamhud

const (
	Inset     = 10
	Columns   = 4
	PadX      = 6
	BandCell  = Width - 2*PadX
	BandInset = 4
)

// Layout uses DIPs in the actual video viewport, excluding docked bars.
// The popup never changes the scale or position of the underlying image.
type Layout struct{ Compact, Band bool }

// Fit is for a centered aspect-fit image.
func Fit(width, height, w, h float32) Layout {
	if w > 0 && h > 0 {
		scale := min(width/w, height/h)
		w, h = w*scale, h*scale
	}
	return Placed(width, height, w, h)
}

// Placed accepts the actual scaled image, including fill, stretch and
// original size. Budget for eight readings to avoid jumping as RTT expires.
// For narrow views prefer four measurements to obscuring a third of the
// height. A sufficiently wide black band can host all eight in two lines.
func Placed(width, height, w, h float32) Layout {
	const fullHeight = 2*Padding + 8*RowHeight
	small := width < 5*Width || height < 3*fullHeight
	if w > 0 && h > 0 {
		right, bottom := (width-w)/2, (height-h)/2
		if right >= Width+Inset || bottom >= fullHeight+Inset {
			return Layout{}
		}
		if width >= Columns*BandCell+2*BandInset {
			if bottom >= 2*RowHeight+2 {
				return Layout{Band: true}
			}
			if small && bottom >= RowHeight+2 {
				return Layout{Compact: true, Band: true}
			}
		}
	}
	return Layout{Compact: small}
}

func BandGrid(n int) (cols, lines int) {
	if n <= 0 {
		return 0, 0
	}
	lines = (n + Columns - 1) / Columns
	return (n + lines - 1) / lines, lines
}

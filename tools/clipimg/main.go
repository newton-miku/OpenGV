package main

import (
	"fmt"

	"opengv/internal/winapi"
)

func main() {
	t := winapi.ClipText()
	fmt.Printf("seq=%d textlen=%d text=%q\n", winapi.ClipSeq(), len(t), t)
	pix, w, h, ok := winapi.ClipGetImage()
	fmt.Printf("image ok=%v %dx%d bytes=%d\n", ok, w, h, len(pix))
}

//go:build cxfx

// VIOLATION HOST-133: G, calls OpenGL with addresses of memory of CX. It needs the new command
// cx-host-abi.graphics-immediate.

package graphics

import (
	"bufio"
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"runtime"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-filetable"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"

	"unsafe"
)

func SliceUI8ToPtr(elements []uint8) unsafe.Pointer {
	count := len(elements)
	if count == 0 {
		return unsafe.Pointer(nil)
	}
	return unsafe.Pointer(&elements[0])
}

func SliceUI32ToPtr(elements []uint32) unsafe.Pointer {
	count := len(elements)
	if count == 0 {
		return unsafe.Pointer(nil)
	}
	return unsafe.Pointer(&elements[0])
}

func SliceI32ToPtr(elements []int32) unsafe.Pointer {
	count := len(elements)
	if count == 0 {
		return unsafe.Pointer(nil)
	}
	return unsafe.Pointer(&elements[0])
}

func SliceF32ToPtr(elements []float32) unsafe.Pointer {
	count := len(elements)
	if count == 0 {
		return unsafe.Pointer(nil)
	}
	return unsafe.Pointer(&elements[0])
}

// The first bytes of the image formats imageDecode reads, as image/png,
// image/jpeg and image/gif register them for image.Decode.
var (
	imageMagicPng  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	imageMagicJpeg = []byte{0xff, 0xd8}
	imageMagicGif  = []byte{'G', 'I', 'F', '8'}
)

// imageDecode decodes the png, jpeg or gif in file, picked by its first bytes
// as image.Decode picks it, without the format name image.Decode returns.
func imageDecode(file filetable.File) (image.Image, error) {
	reader := bufio.NewReader(file)
	magic, _ := reader.Peek(len(imageMagicPng))
	switch {
	case bytes.HasPrefix(magic, imageMagicPng):
		return png.Decode(reader)
	case bytes.HasPrefix(magic, imageMagicJpeg):
		return jpeg.Decode(reader)
	case len(magic) >= 6 && bytes.HasPrefix(magic, imageMagicGif) && magic[5] == 'a':
		return gif.Decode(reader)
	}
	return nil, image.ErrFormat
}

func decodeImg(prgrm *ast.CXProgram, file filetable.File, cpuCopy bool) (pixelBytes []byte, width int32, height int32, pixels []float32) {
	img, err := imageDecode(file)
	if err != nil {
		ast.RuntimeFaultRaise(prgrm, err)
		return
	}

	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, image.Point{0, 0}, draw.Src)
	pixelBytes = rgba.Pix
	width = int32(rgba.Rect.Size().X)
	height = int32(rgba.Rect.Size().Y)
	if cpuCopy {
		pixels = make([]float32, width*height*4)
		var x int32
		var y int32
		for y = 0; y < height; y++ {
			yoffset := y * width * 4
			for x = 0; x < width; x++ {
				var xoffset = yoffset + x*4
				color := rgba.At(int(x), int(y))
				r, g, b, a := color.RGBA()
				pixels[xoffset] = float32(r) / 65535.0
				pixels[xoffset+1] = float32(g) / 65535.0
				pixels[xoffset+2] = float32(b) / 65535.0
				pixels[xoffset+3] = float32(a) / 65535.0
			}
		}
	}
	return
}

const (
	HDRFormatNone = iota
	HDRFormatRLERGBE32
	MINLEN = 8
	MAXLEN = 0x7fff
	// The bytes of an RGBE pixel, red, green, blue and the shared exponent.
	rgbeChannelRed      = 0
	rgbeChannelGreen    = 1
	rgbeChannelBlue     = 2
	rgbeChannelExponent = 3
)

func unpack(file filetable.File, width valuetypes.Pointer, line []byte) bool {
	if width < MINLEN || width > MAXLEN {
		return unpack_(file, width, line)
	}

	file.Read(line[:4])
	if line[rgbeChannelRed] != 2 {
		file.Seek(-4, io.SeekCurrent)
		return unpack_(file, width, line)
	}

	if line[rgbeChannelGreen] != 2 || (line[rgbeChannelBlue]&128) != 0 {
		return unpack_(file, width-1, line[4:])
	}

	var b [1]byte
	for i := valuetypes.Pointer(0); i < 4; i++ {
		for j := valuetypes.Pointer(0); j < width; {
			file.Read(b[:])
			count := valuetypes.Pointer(b[0])
			if count > 128 {
				count &= 127
				file.Read(b[:])
				var repeatedByte int = int(b[0])
				for c := valuetypes.Pointer(0); c < count; c++ {
					line[j+c+i] = byte(repeatedByte)
				}
			} else {
				for c := valuetypes.Pointer(0); c < count; c++ {
					offset := j + c + i
					file.Read(line[offset : offset+1])
				}
			}
		}
	}
	return true
}

func unpack_(file filetable.File, width valuetypes.Pointer, line []byte) bool {
	var rshift uint
	var repeat [4]byte
	for width > 0 {
		file.Read(line[0:4])
		if line[rgbeChannelRed] == 1 && line[rgbeChannelGreen] == 1 && line[rgbeChannelBlue] == 1 {
			for i := line[rgbeChannelExponent] << rshift; i > 0; i-- {
				copy(line[0:4], repeat[:])
				line = line[4:]
				width--
			}
			rshift += 8
		} else {
			copy(repeat[:], line[0:4])
			line = line[4:]
			width--
			rshift = 0
		}
	}
	return true
}

// The header lines of an HDR file that decodeHdr reads.
var (
	hdrRadiance = []byte{'#', '?', 'R', 'A', 'D', 'I', 'A', 'N', 'C', 'E'}
	hdrFormat   = []byte{'F', 'O', 'R', 'M', 'A', 'T', '='}
	hdrRgbe     = []byte{'3', '2', '-', 'b', 'i', 't', '_', 'r', 'l', 'e', '_', 'r', 'g', 'b', 'e'}
	hdrSizeY    = []byte{'-', 'Y'}
	hdrSizeX    = []byte{'+', 'X'}
)

// hdrSizeRead reads the "-Y height +X width" line that follows the header of
// an HDR file, through its newline.
func hdrSizeRead(file filetable.File) (width int, height int, ok bool) {
	var line [64]byte
	lineSizeBytes := 0
	for {
		if lineSizeBytes == len(line) {
			return 0, 0, false
		}
		if count, _ := file.Read(line[lineSizeBytes : lineSizeBytes+1]); count == 0 {
			return 0, 0, false
		}
		if line[lineSizeBytes] == '\n' {
			break
		}
		lineSizeBytes++
	}
	fields := bytes.Fields(line[:lineSizeBytes])
	if len(fields) != 4 || !bytes.Equal(fields[0], hdrSizeY) || !bytes.Equal(fields[2], hdrSizeX) {
		return 0, 0, false
	}
	height, okHeight := hdrDecimal(fields[1])
	width, okWidth := hdrDecimal(fields[3])
	return width, height, okHeight && okWidth
}

// hdrDecimal parses the decimal digits of field, an optional sign first.
func hdrDecimal(field []byte) (int, bool) {
	sign := 1
	if len(field) > 0 && (field[0] == '-' || field[0] == '+') {
		if field[0] == '-' {
			sign = -1
		}
		field = field[1:]
	}
	if len(field) == 0 || len(field) > 9 {
		return 0, false
	}
	parsedInt := 0
	for _, digit := range field {
		if digit < '0' || digit > '9' {
			return 0, false
		}
		parsedInt = parsedInt*10 + int(digit-'0')
	}
	return sign * parsedInt, true
}

// VIOLATION STRHOT-197: E, prints why an HDR file does not decode and goes on without the texture, on a failure branch only, #432.
func decodeHdr(file filetable.File) (pixelBytes []byte, i32Width int32, i32Height int32) {
	pixelBytes = nil
	i32Width = 0
	i32Height = 0

	var format int
	scanner := bufio.NewScanner(file)

	var pos int64
	scanLines := func(buffer []byte, atEOF bool) (advance int, token []byte, err error) {
		advance, token, err = bufio.ScanLines(buffer, atEOF)
		pos += int64(advance)
		return
	}

	scanner.Split(scanLines)
	for scanner.Scan() {
		line := scanner.Bytes()
		if bytes.Equal(line, hdrRadiance) {
		} else if len(line) > 0 && line[0] == '#' {
		} else if bytes.HasPrefix(line, hdrFormat) {
			fields := bytes.Fields(line[len(hdrFormat):])
			if len(fields) == 0 {
				fmt.Printf("Failed to scan format : no format after FORMAT=\n")
				return
			}
			if bytes.Equal(fields[0], hdrRgbe) {
				format = HDRFormatRLERGBE32
			}
		} else if len(line) == 0 {
			break
		}
	}

	if err := scanner.Err(); err != nil {
		fmt.Printf("Failed to scan : err %v\n", scanner.Err())
	}

	if format != HDRFormatRLERGBE32 {
		fmt.Printf("Invalid format %d\n", format)
		return
	}

	file.Seek(pos, 0)

	iwidth, iheight, ok := hdrSizeRead(file)
	if !ok {
		fmt.Printf("Failed to scan width and height : not a -Y height +X width line\n")
		return
	}

	i32Width = int32(iwidth)
	i32Height = int32(iheight)

	width := valuetypes.IntToPtrCast(iwidth)
	height := valuetypes.IntToPtrCast(iheight)

	//var colors []float32 = make([]float32, width*height*3)
	var line []byte = make([]byte, width*4)
	pixelBytes = make([]byte, width*height*3*4)

	for y := valuetypes.Pointer(0); y < height; y++ {
		if unpack(file, width, line) == false {
			fmt.Printf("Failed to unpack line %d\n", y)
			return
		}

		yoffset := y /*(height - y - 1)*/ * width * 3 * 4
		for x := valuetypes.Pointer(0); x < width; x++ {
			loffset := x * 4
			exponent := math.Pow(2.0, float64(int(line[loffset+3])-128))
			xoffset := yoffset + x*3*4
			r := float32(exponent * float64(line[loffset]) / 256.0)
			g := float32(exponent * float64(line[loffset+1]) / 256.0)
			b := float32(exponent * float64(line[loffset+2]) / 256.0)

			valuetypes.F32Write(pixelBytes, xoffset, r)
			valuetypes.F32Write(pixelBytes, xoffset+4, g)
			valuetypes.F32Write(pixelBytes, xoffset+8, b)
		}
	}
	return
}

// uploadTexture loads the program path in pathBytes from the sandbox into the
// bound texture. With cpuCopy it keeps the pixels and returns their handle
// into State.CxfxTexturePixelsTable, otherwise -1.
func uploadTexture(prgrm *ast.CXProgram, pathBytes []byte, target uint32, level uint32, cpuCopy bool) int32 {
	programPath, fileError := sandbox.PathClean(cxfxCallPoolReset(prgrm).StringPoolArenaFree(), pathBytes)
	if fileError != nil {
		cxfxFileFailureReport(prgrm, cxfxFileFailureTexturePath, pathBytes, fileError, nil)
		return -1
	}
	file, fileError := sandbox.FileOpen(prgrm.ProgramFileSystem, programPath)
	if fileError != nil {
		cxfxFileFailureReport(prgrm, cxfxFileFailureTextureOpen, pathBytes, fileError, nil)
		return -1
	}
	defer file.Close()

	texturePixelsIndex := int32(-1)
	ext := texturePathExtension(pathBytes)
	var pixelBytes []byte
	var internalFormat int32
	var inputFormat uint32
	var inputType uint32
	var width int32
	var height int32
	var pixels []float32
	if bytes.Equal(ext, textureExtensionPng) || bytes.Equal(ext, textureExtensionJpeg) || bytes.Equal(ext, textureExtensionJpg) {
		internalFormat = cxglRGBA8
		inputFormat = cxglRGBA
		inputType = cxglUnsignedByte
		pixelBytes, width, height, pixels = decodeImg(prgrm, file, cpuCopy)
		if len(pixels) > 0 {
			texturePixelsIndex = cxfxTexturePixelsAdd(prgrm, TexturePixels{
				TexturePixelsWidth:  width,
				TexturePixelsHeight: height,
				TexturePixelsLevel:  level,
				TexturePixelsValues: pixels,
			})
		}
	} else if bytes.Equal(ext, textureExtensionHdr) {
		internalFormat = cxglRGB16F
		inputFormat = cxglRGB
		inputType = cxglFloat
		pixelBytes, width, height = decodeHdr(file)
	}

	if len(pixelBytes) > 0 {
		cxglTexImage2D(target, int32(level), internalFormat, width, height, 0, inputFormat, inputType, pixelBytes)
	}
	return texturePixelsIndex
}

// gogl
func OpGlNewTexture(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var texture uint32
	cxglEnable(cxglTexture2D)
	cxglGenTextures(1, &texture)
	cxglBindTexture(cxglTexture2D, texture)
	cxglTexParameteri(cxglTexture2D, cxglTextureMinificationFilter, cxglNearest)
	cxglTexParameteri(cxglTexture2D, cxglTextureMagnificationFilter, cxglNearest)
	cxglTexParameteri(cxglTexture2D, cxglTextureWrapS, cxglClampToEdge)
	cxglTexParameteri(cxglTexture2D, cxglTextureWrapT, cxglClampToEdge)

	uploadTexture(prgrm, ast.ProgramStringBytesRead(prgrm, &inputs[0]), cxglTexture2D, 0, false)

	outputs[0].I32Set(prgrm, int32(texture))
}

// OpGlNewTextureCube loads the six faces pattern+posx+extension to
// pattern+negz+extension.
// GCREACH: builds each face path in a new byte slice, once per face, see
// docs/GarbageCollector.md.
func OpGlNewTextureCube(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var texture uint32
	cxglEnable(cxglTextureCubeMap)
	cxglGenTextures(1, &texture)
	cxglBindTexture(cxglTextureCubeMap, texture)
	cxglTexParameteri(cxglTextureCubeMap, cxglTextureMinificationFilter, cxglNearest)
	cxglTexParameteri(cxglTextureCubeMap, cxglTextureMagnificationFilter, cxglNearest)
	cxglTexParameteri(cxglTextureCubeMap, cxglTextureWrapS, cxglClampToEdge)
	cxglTexParameteri(cxglTextureCubeMap, cxglTextureWrapT, cxglClampToEdge)
	cxglTexParameteri(cxglTextureCubeMap, cxglTextureWrapR, cxglClampToEdge)

	var faces = [6][4]byte{{'p', 'o', 's', 'x'}, {'n', 'e', 'g', 'x'}, {'p', 'o', 's', 'y'}, {'n', 'e', 'g', 'y'}, {'p', 'o', 's', 'z'}, {'n', 'e', 'g', 'z'}}
	pattern := ast.ProgramStringBytesRead(prgrm, &inputs[0])
	extension := ast.ProgramStringBytesRead(prgrm, &inputs[1])
	for i := 0; i < 6; i++ {
		path := make([]byte, 0, len(pattern)+len(faces[i])+len(extension))
		path = append(append(append(path, pattern...), faces[i][:]...), extension...)
		uploadTexture(prgrm, path, uint32(cxglTextureCubeMapPositiveX+i), 0, false)
		if prgrm.RuntimeFaultRaised() {
			return
		}
	}
	outputs[0].I32Set(prgrm, int32(texture))
}

func OpCxReleaseTexture(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	*cxfxTexturePixelsGet(prgrm, inputs[0].I32Get(prgrm)) = TexturePixels{}
}

func OpCxTextureGetPixel(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	texture := cxfxTexturePixelsGet(prgrm, inputs[0].I32Get(prgrm))
	x := inputs[1].I32Get(prgrm)
	y := inputs[2].I32Get(prgrm)
	offset := (y*texture.TexturePixelsWidth + x) * 4
	pixels := texture.TexturePixelsValues
	outputs[0].F32Set(prgrm, pixels[offset])
	outputs[1].F32Set(prgrm, pixels[offset+1])
	outputs[2].F32Set(prgrm, pixels[offset+2])
	outputs[3].F32Set(prgrm, pixels[offset+3])
}

func OpGlUploadImageToTexture(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, uploadTexture(prgrm, ast.ProgramStringBytesRead(prgrm, &inputs[0]), uint32(inputs[1].I32Get(prgrm)), uint32(inputs[2].I32Get(prgrm)), inputs[3].BoolGet(prgrm)))
}

// OpGlNewGIF decodes the gif at a program path and returns its handle into
// State.CxfxGifTable with its frame count, loop count and size.
func OpGlNewGIF(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	file, fileError := ast.ProgramSandboxFileOpen(prgrm, &inputs[0], cxfxCallPoolReset(prgrm))
	if fileError != nil {
		cxfxFileFailureReport(prgrm, cxfxFileFailureGifOpen, ast.ProgramStringBytesRead(prgrm, &inputs[0]), fileError, nil)
		return
	}
	defer file.Close()

	animation, err := gif.DecodeAll(bufio.NewReader(file))
	if err != nil {
		cxfxFileFailureReport(prgrm, cxfxFileFailureGifDecode, ast.ProgramStringBytesRead(prgrm, &inputs[0]), nil, err)
		return
	}

	outputs[0].I32Set(prgrm, cxfxGifAdd(prgrm, animation))
	outputs[1].I32Set(prgrm, int32(len(animation.Image)))
	outputs[2].I32Set(prgrm, int32(animation.LoopCount))
	outputs[3].I32Set(prgrm, int32(animation.Config.Width))
	outputs[4].I32Set(prgrm, int32(animation.Config.Height))
}

func OpGlFreeGIF(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	gifIndex := inputs[0].I32Get(prgrm)
	cxfxGifGet(prgrm, gifIndex)
	runStateOf(prgrm).CxfxGifTable[gifIndex] = nil
}

// GCREACH: draws the frame into a new RGBA image, see docs/GarbageCollector.md.
func OpGlGIFFrameToTexture(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	animation := cxfxGifGet(prgrm, inputs[0].I32Get(prgrm))
	frame := inputs[1].I32Get(prgrm)
	texture := inputs[2].I32Get(prgrm)

	img := animation.Image[frame]
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, image.Point{0, 0}, draw.Src)

	cxglBindTexture(cxglTexture2D, uint32(texture))
	cxglTexImage2D(cxglTexture2D, 0, cxglRGBA, int32(rgba.Rect.Size().X), int32(rgba.Rect.Size().Y), 0, cxglRGBA, cxglUnsignedByte, rgba.Pix)

	outputs[0].I32Set(prgrm, int32(animation.Delay[frame]))
	outputs[1].I32Set(prgrm, int32(animation.Disposal[frame]))
}

// GCREACH: allocates on the heap, which adds to the GC pressure,
// see docs/GarbageCollector.md.
func OpGlAppend(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputSlicePointer := outputs[0].Offset
	outputSliceOffset := valuetypes.PtrRead(prgrm.Memory, outputSlicePointer)

	inputSliceOffset := ast.SliceOffsetGet(prgrm, inputs[0].FramePointer, inputs[0].TypeSignature)
	var inputElementCount valuetypes.Pointer
	if inputSliceOffset != 0 {
		inputElementCount = ast.SliceLenGet(prgrm, inputSliceOffset)
	}

	obj := inputs[1].BytesGet(prgrm)

	objectSizeBytes := valuetypes.IntToPtrCast(len(obj))
	outputSliceOffset = ast.SliceResizeEx(prgrm, outputSliceOffset, inputElementCount+objectSizeBytes, 1)
	ast.SliceCopyEx(prgrm, outputSliceOffset, inputSliceOffset, inputElementCount, 1)
	ast.SliceAppendWriteByte(prgrm, outputSliceOffset, obj, inputElementCount)
	outputs[0].PtrSet(prgrm, outputSliceOffset)
}

// gl_1_0
func OpGlTexImage2D(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglTexImage2D(
		uint32(inputs[0].I32Get(prgrm)),
		inputs[1].I32Get(prgrm),
		inputs[2].I32Get(prgrm),
		inputs[3].I32Get(prgrm),
		inputs[4].I32Get(prgrm),
		inputs[5].I32Get(prgrm),
		uint32(inputs[6].I32Get(prgrm)),
		uint32(inputs[7].I32Get(prgrm)),
		inputs[8].SliceBytesGet(prgrm))
}

func OpGlGetTexLevelParameteriv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var outValue int32 = 0
	cxglGetTexLevelParameteriv(
		uint32(inputs[0].I32Get(prgrm)),
		inputs[1].I32Get(prgrm),
		uint32(inputs[2].I32Get(prgrm)),
		&outValue)
	outputs[0].I32Set(prgrm, outValue)
}

// gl_1_1
func OpGlDeleteTextures(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglDeleteTextures(inputs[0].I32Get(prgrm), &inpV1)
}

func OpGlGenTextures(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglGenTextures(inputs[0].I32Get(prgrm), &inpV1)
	outputs[0].I32Set(prgrm, int32(inpV1))
}

// gl_1_5
func OpGlDeleteBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglDeleteBuffers(
		inputs[0].I32Get(prgrm),
		&inpV1)
}

func OpGlGenBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglGenBuffers(
		inputs[0].I32Get(prgrm),
		&inpV1)
	outputs[0].I32Set(prgrm, int32(inpV1))
}

func OpGlBufferData(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglBufferData(
		uint32(inputs[0].I32Get(prgrm)),
		int(inputs[1].I32Get(prgrm)),
		inputs[2].SliceBytesGet(prgrm),
		uint32(inputs[3].I32Get(prgrm)))
}

func OpGlBufferSubData(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglBufferSubData(
		uint32(inputs[0].I32Get(prgrm)),
		int(inputs[1].I32Get(prgrm)),
		int(inputs[2].I32Get(prgrm)),
		inputs[3].SliceBytesGet(prgrm))
}

func OpGlDrawBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglDrawBuffers(
		inputs[0].I32Get(prgrm),
		inputs[1].SliceBytesGet(prgrm))
}

func OpGlBindAttribLocation(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglBindAttribLocation(
		uint32(inputs[0].I32Get(prgrm)),
		uint32(inputs[1].I32Get(prgrm)),
		ast.ProgramStringBytesRead(prgrm, &inputs[2]))
}

func OpGlGetAttribLocation(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := cxglGetAttribLocation(
		uint32(inputs[0].I32Get(prgrm)),
		ast.ProgramStringBytesRead(prgrm, &inputs[1]))
	outputs[0].I32Set(prgrm, outV0)
}

func OpGlGetProgramiv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := cxglGetProgramiv(
		uint32(inputs[0].I32Get(prgrm)),
		uint32(inputs[1].I32Get(prgrm)))
	outputs[0].I32Set(prgrm, outV0)
}

func OpGlGetProgramInfoLog(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := cxglGetProgramInfoLog(
		uint32(inputs[0].I32Get(prgrm)),
		inputs[1].I32Get(prgrm))
	outputs[0].StrBytesSet(prgrm, outV0)
}

func OpGlGetShaderiv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := cxglGetShaderiv(
		uint32(inputs[0].I32Get(prgrm)),
		uint32(inputs[1].I32Get(prgrm)))
	outputs[0].I32Set(prgrm, outV0)
}

func OpGlGetShaderInfoLog(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := cxglGetShaderInfoLog(
		uint32(inputs[0].I32Get(prgrm)),
		inputs[1].I32Get(prgrm))
	outputs[0].StrBytesSet(prgrm, outV0)
}

func OpGlGetUniformLocation(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outV0 := cxglGetUniformLocation(
		uint32(inputs[0].I32Get(prgrm)),
		ast.ProgramStringBytesRead(prgrm, &inputs[1]))
	outputs[0].I32Set(prgrm, outV0)
}

func OpGlShaderSource(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[1].I32Get(prgrm)) {
		return
	}
	cxglShaderSource(
		uint32(inputs[0].I32Get(prgrm)),
		inputs[1].I32Get(prgrm),
		ast.ProgramStringBytesRead(prgrm, &inputs[2]))
}

func OpGlUniform1fv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform1fv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].SliceBytesGet(prgrm))
}

func OpGlUniform2fv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform2fv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].SliceBytesGet(prgrm))
}

func OpGlUniform3fv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform3fv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].SliceBytesGet(prgrm))
}

func OpGlUniform4fv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform4fv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].SliceBytesGet(prgrm))
}

func OpGlUniform1iv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform1iv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].SliceBytesGet(prgrm))
}

func OpGlUniform2iv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform2iv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].SliceBytesGet(prgrm))
}

func OpGlUniform3iv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform3iv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].SliceBytesGet(prgrm))
}

func OpGlUniform4iv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform4iv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].SliceBytesGet(prgrm))
}

func OpGlUniformMatrix2fv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniformMatrix2fv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].BoolGet(prgrm),
		inputs[3].SliceBytesGet(prgrm))
}

func OpGlUniformMatrix3fv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniformMatrix3fv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].BoolGet(prgrm),
		inputs[3].SliceBytesGet(prgrm))
}

func OpGlUniformMatrix4fv(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniformMatrix4fv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].BoolGet(prgrm),
		inputs[3].SliceBytesGet(prgrm))
}

func OpGlUniformV4F(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniform4fv(
		inputs[0].I32Get(prgrm),
		1,
		inputs[1].BytesGet(prgrm))
}

func OpGlUniformM44F(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniformMatrix4fv(
		inputs[0].I32Get(prgrm),
		1,
		inputs[1].BoolGet(prgrm),
		inputs[2].BytesGet(prgrm))
}

func OpGlUniformM44FV(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	cxglUniformMatrix4fv(
		inputs[0].I32Get(prgrm),
		inputs[1].I32Get(prgrm),
		inputs[2].BoolGet(prgrm),
		inputs[3].SliceBytesGet(prgrm))
}

func OpGlClearBufferI(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	color := [4]int32{
		inputs[2].I32Get(prgrm),
		inputs[3].I32Get(prgrm),
		inputs[4].I32Get(prgrm),
		inputs[5].I32Get(prgrm)}

	cxglClearBufferiv(
		uint32(inputs[0].I32Get(prgrm)),
		inputs[1].I32Get(prgrm),
		color[:])
}

func OpGlClearBufferUI(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	color := [4]uint32{
		inputs[2].UI32Get(prgrm),
		inputs[3].UI32Get(prgrm),
		inputs[4].UI32Get(prgrm),
		inputs[5].UI32Get(prgrm)}

	cxglClearBufferuiv(
		uint32(inputs[0].I32Get(prgrm)),
		inputs[1].I32Get(prgrm),
		color[:])
}

func OpGlClearBufferF(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	color := [4]float32{
		inputs[2].F32Get(prgrm),
		inputs[3].F32Get(prgrm),
		inputs[4].F32Get(prgrm),
		inputs[5].F32Get(prgrm)}

	cxglClearBufferfv(
		uint32(inputs[0].I32Get(prgrm)),
		inputs[1].I32Get(prgrm),
		color[:])
}

func OpGlDeleteRenderbuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglDeleteRenderbuffers(inputs[0].I32Get(prgrm), &inpV1)
}

func OpGlGenRenderbuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglGenRenderbuffers(inputs[0].I32Get(prgrm), &inpV1)
	outputs[0].I32Set(prgrm, int32(inpV1))
}

func OpGlDeleteFramebuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglDeleteFramebuffers(inputs[0].I32Get(prgrm), &inpV1)
}

func OpGlGenFramebuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglGenFramebuffers(inputs[0].I32Get(prgrm), &inpV1)
	outputs[0].I32Set(prgrm, int32(inpV1))
}

func OpGlBindVertexArray(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	inpV0 := uint32(inputs[0].I32Get(prgrm))
	if runtime.GOOS == "darwin" {
		cxglBindVertexArrayAPPLE(inpV0)
	} else {
		cxglBindVertexArray(inpV0)
	}
}

func OpGlDeleteVertexArrays(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV0 := inputs[0].I32Get(prgrm)
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	if runtime.GOOS == "darwin" {
		cxglDeleteVertexArraysAPPLE(inpV0, &inpV1)
	} else {
		cxglDeleteVertexArrays(inpV0, &inpV1)
	}
}

func OpGlDeleteVertexArraysCore(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglDeleteVertexArrays(inputs[0].I32Get(prgrm), &inpV1)
}

func OpGlGenVertexArrays(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV0 := inputs[0].I32Get(prgrm)
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	if runtime.GOOS == "darwin" {
		cxglGenVertexArraysAPPLE(inpV0, &inpV1)
	} else {
		cxglGenVertexArrays(inpV0, &inpV1)
	}
	outputs[0].I32Set(prgrm, int32(inpV1))
}

func OpGlGenVertexArraysCore(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if !objectCountSupported(prgrm, inputs[0].I32Get(prgrm)) {
		return
	}
	inpV1 := uint32(inputs[1].I32Get(prgrm))
	cxglGenVertexArrays(inputs[0].I32Get(prgrm), &inpV1)
	outputs[0].I32Set(prgrm, int32(inpV1))
}

var (
	textureExtensionPng  = []byte(".png")
	textureExtensionJpeg = []byte(".jpeg")
	textureExtensionJpg  = []byte(".jpg")
	textureExtensionHdr  = []byte(".hdr")
)

// texturePathExtension returns the extension of the last element of path,
// from its last dot, as filepath.Ext does with '/' as the separator.
func texturePathExtension(path []byte) []byte {
	for i := len(path) - 1; i >= 0 && path[i] != '/'; i-- {
		if path[i] == '.' {
			return path[i:]
		}
	}
	return nil
}

// objectCountSupported is false, and raises a runtime error, for more than one
// object in a call, since an opcode hands over one object name.
func objectCountSupported(prgrm *ast.CXProgram, count int32) bool {
	if count > 1 {
		ast.RuntimeFaultRaise(prgrm, valuetypes.CXRuntimeNotImplemented)
		return false
	}
	return true
}

// glCallMissingReport raises the runtime error of gl.Lightfv, which no build has.
// STRHOT REPORTER: names the call in the error that ends the program, #412.
func glCallMissingReport(prgrm *ast.CXProgram) {
	ast.RuntimeFaultRaise(prgrm, "gl.Lightfv")
}

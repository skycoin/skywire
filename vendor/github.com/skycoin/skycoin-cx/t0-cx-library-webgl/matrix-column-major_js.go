package webgl

import (
	"math"
)

// MatrixColumnMajor is a 4x4 matrix in the column order of OpenGL.
type MatrixColumnMajor [16]float32

// MatrixColumnMajorIdentity is the identity matrix.
var MatrixColumnMajorIdentity = MatrixColumnMajor{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1}

// MatrixColumnMajorMultiply returns left times right.
func MatrixColumnMajorMultiply(left, right MatrixColumnMajor) MatrixColumnMajor {
	var product MatrixColumnMajor
	for column := 0; column < 4; column++ {
		for row := 0; row < 4; row++ {
			var sum float32
			for inner := 0; inner < 4; inner++ {
				sum += left[inner*4+row] * right[column*4+inner]
			}
			product[column*4+row] = sum
		}
	}
	return product
}

// MatrixColumnMajorOrtho is the matrix of glOrtho.
func MatrixColumnMajorOrtho(left, right, bottom, top, near, far float64) MatrixColumnMajor {
	matrix := MatrixColumnMajorIdentity
	matrix[0] = float32(2 / (right - left))
	matrix[5] = float32(2 / (top - bottom))
	matrix[10] = float32(-2 / (far - near))
	matrix[12] = float32(-(right + left) / (right - left))
	matrix[13] = float32(-(top + bottom) / (top - bottom))
	matrix[14] = float32(-(far + near) / (far - near))
	return matrix
}

// MatrixColumnMajorFrustum is the matrix of glFrustum.
func MatrixColumnMajorFrustum(left, right, bottom, top, near, far float64) MatrixColumnMajor {
	var matrix MatrixColumnMajor
	matrix[0] = float32(2 * near / (right - left))
	matrix[5] = float32(2 * near / (top - bottom))
	matrix[8] = float32((right + left) / (right - left))
	matrix[9] = float32((top + bottom) / (top - bottom))
	matrix[10] = float32(-(far + near) / (far - near))
	matrix[11] = -1
	matrix[14] = float32(-2 * far * near / (far - near))
	return matrix
}

// MatrixColumnMajorTranslate is the matrix of glTranslatef.
func MatrixColumnMajorTranslate(x, y, z float32) MatrixColumnMajor {
	matrix := MatrixColumnMajorIdentity
	matrix[12], matrix[13], matrix[14] = x, y, z
	return matrix
}

// MatrixColumnMajorScale is the matrix of glScalef.
func MatrixColumnMajorScale(x, y, z float32) MatrixColumnMajor {
	matrix := MatrixColumnMajorIdentity
	matrix[0], matrix[5], matrix[10] = x, y, z
	return matrix
}

// MatrixColumnMajorRotate is the matrix of glRotatef, angle in degrees
// around the axis x, y, z.
func MatrixColumnMajorRotate(angle, x, y, z float32) MatrixColumnMajor {
	axisMagnitude := float32(math.Sqrt(float64(x*x + y*y + z*z)))
	if axisMagnitude == 0 {
		return MatrixColumnMajorIdentity
	}
	x, y, z = x/axisMagnitude, y/axisMagnitude, z/axisMagnitude
	radians := float64(angle) * math.Pi / 180
	cosine, sine := float32(math.Cos(radians)), float32(math.Sin(radians))
	rest := 1 - cosine
	matrix := MatrixColumnMajorIdentity
	matrix[0] = x*x*rest + cosine
	matrix[1] = y*x*rest + z*sine
	matrix[2] = x*z*rest - y*sine
	matrix[4] = x*y*rest - z*sine
	matrix[5] = y*y*rest + cosine
	matrix[6] = y*z*rest + x*sine
	matrix[8] = x*z*rest + y*sine
	matrix[9] = y*z*rest - x*sine
	matrix[10] = z*z*rest + cosine
	return matrix
}

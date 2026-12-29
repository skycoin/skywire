package programrun

// ExecutorImageRefusalText says why a program has no image, empty when it
// has one.
type ExecutorImageRefusalText string

// ExecutorImageHeapRefusal is why a program that uses the heap has no image.
// An image file holds no root table, which the collector of vm needs.
const ExecutorImageHeapRefusal ExecutorImageRefusalText = "the program uses the heap, and an image file holds no roots for its collector yet, run it with cx"

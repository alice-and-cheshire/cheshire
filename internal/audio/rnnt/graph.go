package rnnt

// graph is the execution of one TFLite graph as Engine and EOU see it
// (*tflite.Model). Tests substitute a deterministic fake: without the library and weights
// neither chunk handling nor EOU could be checked otherwise.
type graph interface {
	SetInput(index int, data []byte) error
	Invoke() error
	Output(index int) ([]byte, error)
	ResizeInput(index int, shape []int) error
	Close() error
}

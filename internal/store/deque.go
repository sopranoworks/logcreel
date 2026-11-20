package store

// deque is a FIFO queue that grows and shrinks with what it holds.
type deque[T any] struct {
	buf  []T
	head int
}

func (d *deque[T]) len() int      { return len(d.buf) - d.head }
func (d *deque[T]) push(v T)      { d.buf = append(d.buf, v) }
func (d *deque[T]) front() T      { return d.buf[d.head] }
func (d *deque[T]) at(i int) T    { return d.buf[d.head+i] }
func (d *deque[T]) view() []T     { return d.buf[d.head:] }
func (d *deque[T]) snapshot() []T { return append([]T(nil), d.buf[d.head:]...) }

func (d *deque[T]) pop() T {
	v := d.buf[d.head]
	var zero T
	d.buf[d.head] = zero
	d.head++
	switch {
	case d.head == len(d.buf):
		d.buf, d.head = nil, 0
	case d.head >= 64 && d.head*2 >= len(d.buf):
		d.buf, d.head = append([]T(nil), d.buf[d.head:]...), 0
	}
	return v
}

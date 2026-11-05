package timerwheel

import (
	"errors"
	"math"
	"time"
)

const (
	hNA_TIMER_LEVELS = 4
)

var (
	ErrTimerRunning       = errors.New("timer is already running")
	ErrWheelSizeNotLog2   = errors.New("timer wheel size must be a power of two")
	ErrLevelDivNotLog2    = errors.New("timer wheel level divider must be a power of two")
	ErrTooManyWheelLevels = errors.New("timer wheel has too many levels")
)

type TimerCallback func(a any, b any)

type Event struct {
	Callback TimerCallback
	A        any
	B        any
}

type Timer struct {
	next      *Timer
	prev      *Timer
	root      *cHTimerBucket
	ticksLeft uint32
	wheel     uint8
	event     Event
}

func (t *Timer) IsRunning() bool {
	return t.root != nil
}

func (t *Timer) detach() {
	if t.root == nil {
		return
	}
	t.next.prev = t.prev
	t.prev.next = t.next
	t.root.decCount()
	t.next = nil
	t.prev = nil
	t.root = nil
}

type cHTimerBucket struct {
	root  Timer
	count uint32
}

func (b *cHTimerBucket) init() {
	b.root.next = &b.root
	b.root.prev = &b.root
	b.count = 0
}

func (b *cHTimerBucket) isEmpty() bool {
	return b.root.next == &b.root
}

func (b *cHTimerBucket) append(t *Timer) {
	t.next = &b.root
	t.prev = b.root.prev
	b.root.prev.next = t
	b.root.prev = t
	t.root = b
	b.count++
}

func (b *cHTimerBucket) pop() *Timer {
	if b.isEmpty() {
		return nil
	}
	t := b.root.next
	t.detach()
	return t
}

func (b *cHTimerBucket) decCount() {
	if b.count == 0 {
		panic("timer bucket count underflow")
	}
	b.count--
}

type cHTimerOneWheel struct {
	buckets      []cHTimerBucket
	activeBucket *cHTimerBucket
	bucketIndex  uint32
	ticks        uint32
	wheelSize    uint32
	wheelMask    uint32
	tickDone     bool
}

func (w *cHTimerOneWheel) initTWOne(size uint32) error {
	if !isPowerOfTwo(size) {
		return ErrWheelSizeNotLog2
	}
	w.wheelSize = size
	w.wheelMask = size - 1
	w.bucketIndex = 0
	w.ticks = 0
	w.tickDone = false
	w.buckets = make([]cHTimerBucket, size)
	for i := range w.buckets {
		w.buckets[i].init()
	}
	w.activeBucket = &w.buckets[0]
	return nil
}

func (w *cHTimerOneWheel) start(t *Timer, ticks uint32) error {
	if t.IsRunning() {
		return ErrTimerRunning
	}
	if ticks == 0 {
		ticks = 1
	}
	cursor := (w.bucketIndex + ticks) & w.wheelMask
	w.buckets[cursor].append(t)
	return nil
}

func (w *cHTimerOneWheel) stop(t *Timer) {
	t.detach()
}

func (w *cHTimerOneWheel) nextTick() bool {
	w.ticks++
	w.bucketIndex++
	if w.tickDone {
		w.tickDone = false
	}
	if w.bucketIndex == w.wheelSize {
		w.bucketIndex = 0
		w.tickDone = true
	}
	w.activeBucket = &w.buckets[w.bucketIndex]
	return w.tickDone
}

func (w *cHTimerOneWheel) popEvent() *Timer {
	return w.activeBucket.pop()
}

func (w *cHTimerOneWheel) activeBucketCount() uint32 {
	return w.activeBucket.count
}

type naHtwStateNum uint8

type cnaTimerExData struct {
	cntState  uint32
	cntPerIte uint32
	cntDiv    uint32
}

type CNATimerWheel struct {
	ticks            [hNA_TIMER_LEVELS]uint32
	wheelSize        uint32
	wheelMask        uint32
	wheelShift       uint32
	wheelLevel1Shift uint32
	wheelLevel1Err   uint32
	totalEvents      uint64
	timerw           [hNA_TIMER_LEVELS]cHTimerOneWheel
	state            naHtwStateNum
	cntDiv           uint16
	maxLevels        uint8
	exData           [hNA_TIMER_LEVELS]cnaTimerExData

	tickDuration time.Duration
}

type Wheel = CNATimerWheel

func New(tick time.Duration, slotCount uint32) (*Wheel, error) {
	return NewTimerWEx(tick, slotCount, defaultLevel1Div(slotCount), hNA_TIMER_LEVELS)
}

func NewTimerWEx(tick time.Duration, size uint32, level1Div uint32, levels uint8) (*CNATimerWheel, error) {
	w := &CNATimerWheel{}
	if err := w.InitTW(tick, size, level1Div, levels); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *CNATimerWheel) InitTW(tick time.Duration, size uint32, level1Div uint32, levels uint8) error {
	if tick <= 0 {
		tick = time.Second
	}
	if size == 0 {
		size = 1024
	}
	if !isPowerOfTwo(size) {
		return ErrWheelSizeNotLog2
	}
	if level1Div == 0 {
		level1Div = defaultLevel1Div(size)
	}
	if !isPowerOfTwo(level1Div) {
		return ErrLevelDivNotLog2
	}
	if level1Div >= size {
		return errors.New("timer wheel level divider must be smaller than wheel size")
	}
	if levels == 0 {
		levels = hNA_TIMER_LEVELS
	}
	if levels > hNA_TIMER_LEVELS {
		return ErrTooManyWheelLevels
	}
	for i := 0; i < hNA_TIMER_LEVELS; i++ {
		if err := w.timerw[i].initTWOne(size); err != nil {
			return err
		}
		w.ticks[i] = 0
		w.exData[i] = cnaTimerExData{}
	}

	w.tickDuration = tick
	w.wheelSize = size
	w.wheelMask = size - 1
	w.wheelShift = log2Shift(size)
	w.wheelLevel1Shift = w.wheelShift - log2Shift(level1Div)
	w.wheelLevel1Err = (1 << w.wheelLevel1Shift) - 1
	w.maxLevels = levels
	w.cntDiv = uint16(1 << w.wheelLevel1Shift)
	w.totalEvents = 0

	levelShift := w.wheelLevel1Shift
	for i := uint8(1); i < hNA_TIMER_LEVELS; i++ {
		w.exData[i].cntDiv = 1 << levelShift
		levelShift += w.wheelLevel1Shift
	}
	return nil
}

func (w *CNATimerWheel) Start(t *Timer, delay time.Duration, event Event) error {
	if t.IsRunning() {
		return ErrTimerRunning
	}
	ticks := w.durationToTicks(delay)
	t.event = event
	w.totalEvents++
	if err := w.startNoCount(t, ticks); err != nil {
		w.totalEvents--
		t.event = Event{}
		return err
	}
	return nil
}

func (w *CNATimerWheel) Stop(t *Timer) {
	if !t.IsRunning() {
		return
	}
	w.timerw[t.wheel].stop(t)
	t.ticksLeft = 0
	t.event = Event{}
	w.totalEvents--
}

func (w *CNATimerWheel) ActiveTimers() uint64 {
	return w.totalEvents
}

func (w *CNATimerWheel) OnTick() {
	w.onTick()
}

func (w *CNATimerWheel) onTick() {
	w.onTickLevel0()
	for level := uint8(1); level < w.maxLevels; level++ {
		w.onTickLevel(level)
	}
}

func (w *CNATimerWheel) startNoCount(t *Timer, ticks uint32) error {
	if ticks < w.wheelSize {
		t.ticksLeft = 0
		t.wheel = 0
		return w.timerw[0].start(t, ticks)
	}
	return w.restart(t, ticks)
}

func (w *CNATimerWheel) restart(t *Timer, ticks uint32) error {
	levelErr := w.wheelLevel1Err + 1
	levelShift := w.wheelLevel1Shift
	for level := uint8(1); level < w.maxLevels; level++ {
		nticks := (ticks + (levelErr - 1)) >> levelShift
		if nticks < w.wheelSize {
			if nticks < 2 {
				nticks = 2
			}
			t.ticksLeft = 0
			t.wheel = level
			return w.timerw[level].start(t, nticks-1)
		}
		levelErr <<= w.wheelLevel1Shift
		levelShift += w.wheelLevel1Shift
	}

	levelShift -= w.wheelLevel1Shift
	covered := (w.wheelSize - 1) << levelShift
	if covered >= ticks {
		t.ticksLeft = 0
	} else {
		t.ticksLeft = ticks - covered
	}
	t.wheel = w.maxLevels - 1
	return w.timerw[w.maxLevels-1].start(t, w.wheelSize-1)
}

func (w *CNATimerWheel) onTickLevel0() {
	tm := &w.timerw[0]
	w.drainLevel(tm)
	tm.nextTick()
	w.ticks[0]++
}

func (w *CNATimerWheel) onTickLevel(level uint8) {
	tm := &w.timerw[level]
	if tm.activeBucketCount() != 0 {
		w.drainLevel(tm)
	}
	w.onTickLevelInc(level)
}

func (w *CNATimerWheel) onTickLevelInc(level uint8) {
	ed := &w.exData[level]
	ed.cntState++
	if ed.cntState < ed.cntDiv {
		return
	}
	ed.cntState = 0
	tm := &w.timerw[level]
	tm.nextTick()
	w.ticks[level]++
}

func (w *CNATimerWheel) drainLevel(tm *cHTimerOneWheel) {
	for {
		timer := tm.popEvent()
		if timer == nil {
			break
		}
		if timer.ticksLeft > 0 {
			remaining := timer.ticksLeft
			timer.ticksLeft = 0
			if err := w.startNoCount(timer, remaining); err != nil {
				w.totalEvents--
				timer.event = Event{}
			}
			continue
		}
		event := timer.event
		timer.event = Event{}
		timer.ticksLeft = 0
		w.totalEvents--
		if event.Callback != nil {
			event.Callback(event.A, event.B)
		}
	}
}

func (w *CNATimerWheel) durationToTicks(delay time.Duration) uint32 {
	if delay <= 0 {
		return 1
	}
	ticks := uint64((delay + w.tickDuration - 1) / w.tickDuration)
	if ticks == 0 {
		return 1
	}
	if ticks > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(ticks)
}

func defaultLevel1Div(size uint32) uint32 {
	if size >= 16 {
		return 16
	}
	return 2
}

func isPowerOfTwo(value uint32) bool {
	return value != 0 && value&(value-1) == 0
}

func log2Shift(value uint32) uint32 {
	var shift uint32
	for value > 1 {
		value >>= 1
		shift++
	}
	return shift
}

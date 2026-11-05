package timerwheel

// Advance is equivalent to calling OnTick ticks times. It skips empty buckets,
// retaining the same wheel positions, callback ordering and callback rearming.
// Like OnTick, it must be called by the wheel's owner. It does not advance an
// external clock; callers simulating time should stop at observable deadlines.
func (w *CNATimerWheel) Advance(ticks uint64) {
	for ticks > 0 {
		skip := ticks
		for level := uint8(0); level < w.maxLevels; level++ {
			tm := &w.timerw[level]
			for distance := uint32(0); distance < tm.wheelSize; distance++ {
				if tm.buckets[(tm.bucketIndex+distance)&tm.wheelMask].isEmpty() {
					continue
				}
				until := uint64(distance)
				if level > 0 && distance > 0 {
					ed := &w.exData[level]
					until = uint64(ed.cntDiv-ed.cntState) + uint64(distance-1)*uint64(ed.cntDiv)
				}
				if until < skip {
					skip = until
				}
				break
			}
		}
		if skip > 0 {
			w.skipEmpty(skip)
			ticks -= skip
		} else {
			w.OnTick()
			ticks--
		}
	}
}

func (w *CNATimerWheel) skipEmpty(ticks uint64) {
	for level := uint8(0); level < w.maxLevels; level++ {
		steps := ticks
		if level > 0 {
			ed := &w.exData[level]
			total := uint64(ed.cntState) + ticks
			steps = total / uint64(ed.cntDiv)
			ed.cntState = uint32(total % uint64(ed.cntDiv))
		}
		tm := &w.timerw[level]
		if steps > 0 {
			tm.bucketIndex = uint32((uint64(tm.bucketIndex) + steps) & uint64(tm.wheelMask))
			tm.tickDone = tm.bucketIndex == 0
			tm.activeBucket = &tm.buckets[tm.bucketIndex]
			tm.ticks += uint32(steps)
			w.ticks[level] += uint32(steps)
		}
	}
}

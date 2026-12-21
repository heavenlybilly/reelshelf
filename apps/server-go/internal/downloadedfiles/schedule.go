package downloadedfiles

import (
	"errors"
	"fmt"
	"os"
	"time"
)

func (s *Service) setScheduleInterval(interval time.Duration) {
	if interval < 0 {
		interval = 0
	}
	s.scheduleMu.Lock()
	s.interval = interval
	s.scheduleMu.Unlock()
}

// UpdateSchedule изменяет интервал фонового сканирования без перезапуска сервера.
// Нулевой интервал отключает автоматические обходы.
func (s *Service) UpdateSchedule(interval time.Duration) {
	s.setScheduleInterval(interval)
	select {
	case s.scheduleWake <- struct{}{}:
	default:
	}
}

func (s *Service) scheduleDuration() time.Duration {
	s.scheduleMu.Lock()
	defer s.scheduleMu.Unlock()
	return s.interval
}

// Schedule запускает фоновый планировщик до отмены контекста сервиса.
func (s *Service) Schedule(interval time.Duration) {
	s.setScheduleInterval(interval)
	recoveryTick := time.NewTicker(30 * time.Second)
	defer recoveryTick.Stop()
	select {
	case <-s.scheduleWake:
	default:
	}
	for {
		delay := s.scheduleDuration()
		var timer *time.Timer
		var tick <-chan time.Time
		if delay > 0 {
			timer = time.NewTimer(delay)
			tick = timer.C
		}
	waitForScan:
		for {
			select {
			case <-recoveryTick.C:
				if err := s.RecoverInterrupted(); err != nil && s.ctx.Err() == nil {
					fmt.Fprintln(os.Stderr, "downloads recovery:", err)
				}
			case <-s.ctx.Done():
				if timer != nil {
					timer.Stop()
				}
				return
			case <-s.scheduleWake:
				if timer != nil {
					timer.Stop()
				}
				break waitForScan
			case <-tick:
				if timer != nil {
					timer.Stop()
				}
				if s.ctx.Err() != nil {
					return
				}
				if s.running() == nil {
					if _, err := s.start("scheduled"); err != nil {
						var public *Error
						if !errors.As(err, &public) {
							fmt.Fprintln(os.Stderr, "downloads scan schedule:", err)
						}
					}
				}
				break waitForScan
			}
		}
	}
}

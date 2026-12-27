package booking

import (
	"fmt"
	"sync"

	"github.com/ekonugroho98/be-bookingkuy/internal/shared/logger"
)

// StateMachine manages booking state transitions
type StateMachine struct {
	mu      sync.Mutex
	booking *Booking
}

// NewStateMachine creates a new state machine
func NewStateMachine(booking *Booking) *StateMachine {
	return &StateMachine{
		booking: booking,
	}
}

// Transition transitions the booking to a new state
func (sm *StateMachine) Transition(newStatus BookingStatus) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if !sm.booking.CanTransitionTo(newStatus) {
		return fmt.Errorf("invalid state transition from %s to %s", sm.booking.Status, newStatus)
	}

	oldStatus := sm.booking.Status
	sm.booking.Status = newStatus

	logger.Infof("Booking %s transitioned from %s to %s", sm.booking.ID, oldStatus, newStatus)
	return nil
}

// GetStatus returns current booking status
func (sm *StateMachine) GetStatus() BookingStatus {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	return sm.booking.Status
}

// IsFinal checks if current state is final
func (sm *StateMachine) IsFinal() bool {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	return sm.booking.Status == StatusCompleted || sm.booking.Status == StatusCancelled
}

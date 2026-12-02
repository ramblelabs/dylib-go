package abi

import (
	"encoding/binary"
	"errors"
	"strings"
	"sync"
)

// ErrPoolClosed indicates a PlanPool has already been closed.
var ErrPoolClosed = errors.New("ABI plan pool is closed")

// PlanPool shares prepared physical call resources (CIFs, aggregate layouts,
// and bounded call buffer pools) across independent CallPlan owners such as
// multiple dylib sessions or hot-reloaded generations.
//
// Each Prepare call returns an independently owned *CallPlan whose logical
// signature, validation, pointee contracts, and Close lifetime stay separate.
// Closing a returned plan releases only that handle while keeping the physical
// prototype warm in the pool. Closing the PlanPool retires pool lookups and
// releases prototype references; already-prepared plans stay alive until their
// own Close calls complete. Do not copy a PlanPool.
type PlanPool struct {
	mu     sync.Mutex
	closed bool
	plans  map[string]*CallPlan
}

// NewPlanPool creates an empty cross-session physical ABI plan pool.
func NewPlanPool() *PlanPool {
	return &PlanPool{plans: make(map[string]*CallPlan)}
}

// Size reports the number of distinct physical ABI shapes retained by the pool.
func (p *PlanPool) Size() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.plans)
}

// Prepare returns a CallPlan for signature that shares native physical
// resources with any pooled plan of equal ABIShape. Callers must close every
// returned CallPlan independently of the PlanPool.
func (p *PlanPool) Prepare(signature Signature) (*CallPlan, error) {
	if p == nil {
		return nil, ErrPoolClosed
	}
	_, physical, err := planSignatures(signature)
	if err != nil {
		return nil, err
	}
	key := abiShapeKey(abiShape(physical))

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ErrPoolClosed
	}
	if proto := p.plans[key]; proto != nil {
		shared, err := proto.Share(signature)
		p.mu.Unlock()
		return shared, err
	}
	p.mu.Unlock()

	fresh, err := Prepare(signature)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = fresh.Close()
		return nil, ErrPoolClosed
	}
	if existing := p.plans[key]; existing != nil {
		shared, err := existing.Share(signature)
		p.mu.Unlock()
		_ = fresh.Close()
		return shared, err
	}
	shared, err := fresh.Share(signature)
	if err != nil {
		p.mu.Unlock()
		_ = fresh.Close()
		return nil, err
	}
	if p.plans == nil {
		p.plans = make(map[string]*CallPlan)
	}
	p.plans[key] = fresh
	p.mu.Unlock()
	return shared, nil
}

// Close retires the pool and releases its prototype references. Previously
// returned CallPlans remain valid until their own Close calls finish.
func (p *PlanPool) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	plans := p.plans
	p.plans = nil
	p.mu.Unlock()
	for _, plan := range plans {
		_ = plan.Close()
	}
	return nil
}

func abiShapeKey(shape Signature) string {
	var b strings.Builder
	b.Grow(8 + len(shape.Args))
	b.WriteByte(byte(shape.Convention))
	if shape.Variadic {
		b.WriteByte(1)
	} else {
		b.WriteByte(0)
	}
	writeShapeNumber(&b, uint64(shape.FixedArgs))
	writeShapeType(&b, shape.ReturnType())
	writeShapeNumber(&b, uint64(len(shape.Args)))
	for i := range shape.Args {
		writeShapeType(&b, shape.ArgumentType(i))
	}
	return b.String()
}

func writeShapeNumber(b *strings.Builder, n uint64) {
	var buf [binary.MaxVarintLen64]byte
	b.Write(buf[:binary.PutUvarint(buf[:], n)])
}

func writeShapeType(b *strings.Builder, d TypeDesc) {
	b.WriteByte(byte(d.Type))
	switch d.Type {
	case Struct:
		writeShapeNumber(b, uint64(len(d.Fields)))
		for _, field := range d.Fields {
			writeShapeType(b, field.Type)
		}
	case Array:
		writeShapeNumber(b, uint64(d.Len))
		writeShapeType(b, *d.Elem)
	}
}

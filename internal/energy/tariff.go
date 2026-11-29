// Package energy records an electricity meter and estimates the bill.
//
// The tariff model follows the EPS (Serbia) "guaranteed supply" bill for
// households with a two-rate meter:
//
//   - consumption zones per billing month: green up to 350 kWh, blue up to
//     1200 kWh, red above; limits are defined for 30 days and scale with the
//     number of days (11.67 and 40 kWh per day);
//   - within each zone the month's high/low rate (VT/NT) ratio is kept;
//   - fixed monthly items (billing power, supplier fee, TV fee), per-kWh fees,
//     excise 7.5 % on energy + fees, VAT 20 % on top.
package energy

import (
	"math"
	"time"
)

// Zone is an EPS consumption zone.
type Zone int

const (
	Green Zone = iota
	Blue
	Red
)

func (z Zone) String() string {
	return [...]string{"🟢 зелёная", "🔵 голубая", "🔴 красная"}[z]
}

// Tariff holds prices in RSD (before excise and VAT unless noted).
type Tariff struct {
	GreenLimit, BlueLimit float64    // kWh per 30 days: zone upper bounds
	PriceVT, PriceNT      [3]float64 // per kWh, by zone
	NTFrom, NTTo          int        // low-rate hours [from, to) local time
	PowerPrice            float64    // per kW of billing power per month
	BillingPowerKW        float64    // customer's billing power (from the bill)
	SupplierFee           float64    // per month
	FeePerKWh             float64    // renewable incentive + efficiency fees
	Excise, VAT           float64    // rates
	TVFee                 float64    // per month, outside VAT
}

// EPS is the guaranteed-supply tariff in force since 1 Oct 2025 (zone limits
// 350/1200 kWh; red zone = 2 × blue). Belgrade distribution area: low rate
// 00:00–08:00. Fees and fixed items as on the October 2026 bill.
var EPS = Tariff{
	GreenLimit: 350, BlueLimit: 1200,
	PriceVT: [3]float64{9.6136, 14.4203, 28.8407},
	PriceNT: [3]float64{2.4034, 3.6051, 7.2102},
	NTFrom:  0, NTTo: 8,
	PowerPrice:  60.8947,
	SupplierFee: 160.67,
	FeePerKWh:   0.801 + 0.015,
	Excise:      0.075, VAT: 0.20,
	TVFee: 349,
}

// IsNT reports whether a local time falls in the low-rate window.
func (t Tariff) IsNT(local time.Time) bool {
	h := local.Hour()
	return h >= t.NTFrom && h < t.NTTo
}

// Limits returns the green and blue upper bounds for a billing period of days.
func (t Tariff) Limits(days int) (green, blue float64) {
	return t.GreenLimit * float64(days) / 30, t.BlueLimit * float64(days) / 30
}

// ZoneOf is the zone a month-to-date consumption falls in.
func (t Tariff) ZoneOf(kwh float64, days int) Zone {
	g, b := t.Limits(days)
	switch {
	case kwh <= g:
		return Green
	case kwh <= b:
		return Blue
	}
	return Red
}

// EnergyCost is the energy charge (bill line 3) for a month's consumption
// split into vt and nt, in a billing period of days.
func (t Tariff) EnergyCost(vt, nt float64, days int) float64 {
	total := vt + nt
	if total <= 0 {
		return 0
	}
	g, b := t.Limits(days)
	parts := [3]float64{
		math.Min(total, g),
		math.Max(0, math.Min(total, b)-g),
		math.Max(0, total-b),
	}
	share := vt / total // VT share is kept within every zone
	var cost float64
	for z, kwh := range parts {
		cost += kwh * (share*t.PriceVT[z] + (1-share)*t.PriceNT[z])
	}
	return cost
}

// Breakdown is an estimated bill for a period.
type Breakdown struct {
	VT, NT   float64 // kWh
	Energy   float64 // energy charge
	Fixed    float64 // billing power + supplier fee, pro rata
	Fees     float64 // per-kWh fees
	Excise   float64
	VAT      float64
	TVFee    float64 // pro rata
	Total    float64
	MonthKWh float64 // month-to-date consumption at the end of the period
	Zone     Zone    // zone at the end of the period
}

// KWh is the total consumption.
func (b Breakdown) KWh() float64 { return b.VT + b.NT }

// finish adds fees and taxes to energy and fixed items.
func (t Tariff) finish(b Breakdown, monthShare float64) Breakdown {
	b.Fixed = (t.PowerPrice*t.BillingPowerKW + t.SupplierFee) * monthShare
	b.Fees = t.FeePerKWh * b.KWh()
	base := b.Energy + b.Fixed + b.Fees
	b.Excise = base * t.Excise
	b.VAT = (base + b.Excise) * t.VAT
	b.TVFee = t.TVFee * monthShare
	b.Total = base + b.Excise + b.VAT + b.TVFee
	return b
}

// Bill estimates a whole billing month (no payment discount).
func (t Tariff) Bill(vt, nt float64, days int) Breakdown {
	b := Breakdown{VT: vt, NT: nt, Energy: t.EnergyCost(vt, nt, days), MonthKWh: vt + nt, Zone: t.ZoneOf(vt+nt, days)}
	return t.finish(b, 1)
}

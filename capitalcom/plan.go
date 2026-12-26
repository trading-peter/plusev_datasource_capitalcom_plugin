package capitalcom

import (
	"errors"
	"fmt"
	"strings"

	ex "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
)

// planKind is the venue operation one plan performs.
type planKind int

const (
	// planOpenPosition: a market entry, with its protection legs as the
	// stopLevel/profitLevel of the same POST /positions.
	planOpenPosition planKind = iota
	// planPlaceOrder: a pending LIMIT/STOP entry, with its protection legs
	// attached to the same POST /workingorders.
	planPlaceOrder
	// planClosePosition: a reduce-only market order — closes an open deal.
	planClosePosition
	// planAttachLevel: a standalone reduce-only stop/take leg — becomes a
	// level of the open position it protects (PUT /positions/{deal}).
	planAttachLevel
)

// orderPlan is one venue operation answering one or more orders of a batch.
// entry is the request index of the entry order (of the standalone order for
// the last two kinds); stop/take are the indexes of its attached legs, -1
// when it has none. For planAttachLevel exactly one of stop/take is set.
type orderPlan struct {
	kind    planKind
	groupID string
	entry   int
	stop    int
	take    int
}

// PlanOrders sorts a createOrders batch into venue operations.
//
// Orders sharing a GroupID form a bracket: the entry (its non-reduce-only
// order) carries the group's reduce-only stop/take legs as attached levels
// — one venue call, so a refused level refuses the entry too and no position
// is ever left unprotected. A reduce-only order without an entry in its
// group acts on an already open position: a market order closes one, a
// stop/take leg attaches to one. Everything else is refused per order
// (errors, keyed by request index) while the rest of the batch proceeds.
func PlanOrders(orders []ex.CreateOrderParams) ([]orderPlan, map[int]error) {
	errs := make(map[int]error)
	plans := make([]orderPlan, 0, len(orders))

	var keys []string
	members := make(map[string][]int, len(orders))
	for i, o := range orders {
		key := o.GroupID
		if key == "" {
			key = fmt.Sprintf("#%d", i)
		}

		if _, seen := members[key]; !seen {
			keys = append(keys, key)
		}

		members[key] = append(members[key], i)
	}

	for _, key := range keys {
		idx := members[key]

		entry, legs, extra := -1, []int{}, []int{}
		for _, i := range idx {
			if orders[i].ReduceOnly {
				legs = append(legs, i)
			} else if entry == -1 {
				entry = i
			} else {
				extra = append(extra, i)
			}
		}

		if entry == -1 {
			for _, i := range legs {
				plan, err := standalonePlan(orders[i], i)
				if err != nil {
					errs[i] = err
					continue
				}

				plans = append(plans, plan)
			}

			continue
		}

		kind, err := EntryKind(orders[entry].Type)
		if err != nil {
			// nothing is placed: the legs have nothing to protect
			for _, i := range append([]int{entry}, legs...) {
				errs[i] = err
			}
		} else {
			plan := orderPlan{kind: kind, groupID: orders[entry].GroupID, entry: entry, stop: -1, take: -1}

			for _, i := range legs {
				switch orders[i].Type {
				case acct.OrderTypeStop, acct.OrderTypeStopMarket:
					if plan.stop != -1 {
						errs[i] = errors.New("only one stop level can be attached to an entry")
					} else {
						plan.stop = i
					}
				case acct.OrderTypeTakeProfit, acct.OrderTypeTakeProfitMarket:
					if plan.take != -1 {
						errs[i] = errors.New("only one take-profit level can be attached to an entry")
					} else {
						plan.take = i
					}
				default:
					errs[i] = fmt.Errorf("a reduceOnly %s order cannot be attached to an entry on Capital.com — attach a stop or take-profit level instead", orders[i].Type)
				}
			}

			plans = append(plans, plan)
		}

		// further entries of the group stand alone: the legs belong to the first
		for _, i := range extra {
			kind, err := EntryKind(orders[i].Type)
			if err != nil {
				errs[i] = err
				continue
			}

			plans = append(plans, orderPlan{kind: kind, groupID: orders[i].GroupID, entry: i, stop: -1, take: -1})
		}
	}

	return plans, errs
}

// standalonePlan classifies a reduce-only order that has no entry in its
// group.
func standalonePlan(o ex.CreateOrderParams, index int) (orderPlan, error) {
	plan := orderPlan{groupID: o.GroupID, entry: index, stop: -1, take: -1}

	switch o.Type {
	case acct.OrderTypeMarket:
		plan.kind = planClosePosition
	case acct.OrderTypeStop, acct.OrderTypeStopMarket:
		plan.kind, plan.stop = planAttachLevel, index
	case acct.OrderTypeTakeProfit, acct.OrderTypeTakeProfitMarket:
		plan.kind, plan.take = planAttachLevel, index
	default:
		return orderPlan{}, fmt.Errorf("reduceOnly %s orders are not supported by Capital.com: the venue has no reduce-only working orders — close with a market order, or attach a stop/take-profit level", o.Type)
	}

	return plan, nil
}

// EntryKind classifies an entry order by what the venue can place for it.
// A stop or take-profit trigger fills at market (CFDs have no book), so the
// limit-executing variants, trailing stops and post-only policies have no
// counterpart and are refused here as they are by the declared capabilities.
// Exported so the plugin's capability declaration can be checked against it.
func EntryKind(t acct.OrderType) (planKind, error) {
	switch t {
	case acct.OrderTypeMarket:
		return planOpenPosition, nil
	case acct.OrderTypeLimit, acct.OrderTypeTakeProfit, acct.OrderTypeTakeProfitMarket,
		acct.OrderTypeStop, acct.OrderTypeStopMarket:
		return planPlaceOrder, nil
	}

	return 0, fmt.Errorf("order type %s is not supported by Capital.com (a triggered order fills at market: no stop-limit, no trailing stop)", t)
}

// levelPrice is the trigger a stop/take leg attaches.
func levelPrice(o ex.CreateOrderParams) (float64, error) {
	trigger := strings.TrimSpace(o.TriggerPrice)
	if trigger == "" {
		trigger = strings.TrimSpace(o.StopPrice)
	}

	if trigger == "" {
		trigger = strings.TrimSpace(o.TakeProfitPrice)
	}

	return parseFloat(trigger)
}

// isStopOrder reports whether a pending-entry request is a STOP (fills at
// market when the level trades) rather than a LIMIT.
func isStopOrder(o ex.CreateOrderParams) bool {
	return o.Type == acct.OrderTypeStop || o.Type == acct.OrderTypeStopMarket
}

// entryPrice is the level of a pending entry: its trigger for a stop, its
// limit price otherwise.
func entryPrice(o ex.CreateOrderParams) (float64, error) {
	price := strings.TrimSpace(o.Price)
	switch o.Type {
	case acct.OrderTypeStop, acct.OrderTypeStopMarket:
		price = firstNonEmpty(o.TriggerPrice, o.StopPrice)
	case acct.OrderTypeTakeProfit, acct.OrderTypeTakeProfitMarket:
		price = firstNonEmpty(o.TriggerPrice, o.TakeProfitPrice)
	}

	return parseFloat(price)
}

// firstNonEmpty is the first value that is not blank.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}

	return ""
}

// openedDealID is the position (or pending order) a confirm opened: the
// affected deal that was OPENED, else the first affected deal, else the
// confirm's own deal id. A market entry's own dealId is the order; the
// position it opened is the affected one.
func openedDealID(cf *confirm) string {
	for _, d := range cf.AffectedDeals {
		if strings.EqualFold(d.Status, "OPENED") {
			return d.DealID
		}
	}

	if len(cf.AffectedDeals) > 0 {
		return cf.AffectedDeals[0].DealID
	}

	return cf.DealID
}

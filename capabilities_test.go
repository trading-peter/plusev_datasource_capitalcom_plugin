package main

import (
	"testing"

	"github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange"
	acct "github.com/plusev-terminal/go-plugin-common/v2/datasrc/exchange/account"
	"github.com/plusev-terminal/go-plugin-common/v2/plugin"
	tt "github.com/plusev-terminal/go-plugin-common/v2/trading"
	"github.com/trading-peter/plusev_datasource_capitalcom_plugin/capitalcom"
)

// The host rejects any order feature the declaration does not list, and the
// planner refuses anything the venue cannot place: the two must agree, or an
// order either reaches a venue that ignores part of it or is refused twice.
func TestDeclaredOrderTypesAreAllPlannable(t *testing.T) {
	caps := (&CapitalComPlugin{}).GetOrderCapabilities()

	if len(caps.OrderTypes) == 0 {
		t.Fatal("the plugin registers createOrders: it must declare its order types")
	}

	for _, orderType := range caps.OrderTypes {
		if _, err := capitalcom.EntryKind(orderType); err != nil {
			t.Fatalf("declared order type %s cannot be placed: %v", orderType, err)
		}
	}
}

func TestUndeclaredFeaturesAreRefusedByThePlannerToo(t *testing.T) {
	caps := (&CapitalComPlugin{}).GetOrderCapabilities()

	// the limit-executing variants and trailing stops: no counterpart on the venue
	for _, orderType := range []acct.OrderType{acct.OrderTypeStopLimit, acct.OrderTypeTakeProfitLimit, acct.OrderTypeTrailingStop} {
		if _, err := capitalcom.EntryKind(orderType); err == nil {
			t.Fatalf("%s must be refused by the planner", orderType)
		}

		check := caps.Check(exchange.CreateOrderParams{Market: tt.Market{Symbol: "BTCUSD", AssetType: tt.AssetTypePerpetual}, Side: acct.OrderSideBuy, Type: orderType, Quantity: "1", Price: "1", TriggerPrice: "1"})
		if check == nil {
			t.Fatalf("%s must be undeclared", orderType)
		}
	}

	// flags the venue cannot honour
	for name, order := range map[string]exchange.CreateOrderParams{
		"postOnly":      {Market: tt.Market{Symbol: "BTCUSD", AssetType: tt.AssetTypePerpetual}, Side: acct.OrderSideBuy, Type: acct.OrderTypeLimit, Quantity: "1", Price: "1", PostOnly: true},
		"clientOrderId": {Market: tt.Market{Symbol: "BTCUSD", AssetType: tt.AssetTypePerpetual}, Side: acct.OrderSideBuy, Type: acct.OrderTypeLimit, Quantity: "1", Price: "1", ClientOrderID: "x"},
		"ioc":           {Market: tt.Market{Symbol: "BTCUSD", AssetType: tt.AssetTypePerpetual}, Side: acct.OrderSideBuy, Type: acct.OrderTypeLimit, Quantity: "1", Price: "1", TimeInForce: acct.TimeInForceIOC},
		"spot":          {Market: tt.Market{Symbol: "BTCUSD", AssetType: tt.AssetTypeSpot}, Side: acct.OrderSideBuy, Type: acct.OrderTypeMarket, Quantity: "1"},
	} {
		if err := caps.Check(order); err == nil {
			t.Fatalf("%s must be undeclared", name)
		}
	}
}

// What GetMarkets publishes is what orders accept.
func TestDeclaredAssetTypesMatchTheMarketUniverse(t *testing.T) {
	caps := (&CapitalComPlugin{}).GetOrderCapabilities()

	for _, assetType := range []tt.AssetType{tt.AssetTypePerpetual, tt.AssetTypeFutures} {
		if !caps.SupportsAssetType(assetType) {
			t.Fatalf("Capital.com publishes %s markets; orders must accept them", assetType)
		}
	}
}

// GLF only trades through connections that register every command it needs.
func TestRegistersTheCommandsGLFRequires(t *testing.T) {
	router := plugin.NewCommandRouter()
	(&CapitalComPlugin{}).RegisterCommands(router)

	registered := map[string]bool{}
	for _, name := range router.GetRegisteredCommands() {
		registered[name] = true
	}

	for _, name := range []string{exchange.CMD_GET_MARKETS, exchange.CMD_GET_OHLCV, exchange.CMD_OHLCV_STREAM, exchange.CMD_GET_POSITIONS, exchange.CMD_GET_ORDERS, exchange.CMD_CREATE_ORDERS, exchange.CMD_CANCEL_ORDERS} {
		if !registered[name] {
			t.Fatalf("GLF needs %s", name)
		}
	}
}

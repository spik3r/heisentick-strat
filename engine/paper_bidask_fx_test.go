package engine

import (
	"reflect"
	"strings"
	"testing"
)

func fxBidAskRequest(t *testing.T, base string) PaperBidAskRequest {
	t.Helper()
	r := bidAskTestRequest(t)
	r.Route.Symbol = base + "USD"
	r.Source = strings.ReplaceAll(r.Source, "XAUUSD", r.Route.Symbol)
	r.Source = strings.Replace(r.Source, "risk: 200 USD", "risk: 6 USD", 1)
	r.Product.Instrument = base + "_USD"
	r.Product.QuantityUnit = base
	r.Product.PriceUnit = "USD/" + base
	r.Economics.EntryFee = "0.000025"
	r.Economics.ExitFee = "0.000025"
	r.Economics.SlippageFixed = "0.00001"
	r.Economics.QuantityQuantum = "1"
	r.Economics.QuantityMinimum = "1"
	for _, record := range r.Records[:3] {
		record.Bar.Mid = BidAskOHLC{"1.1", "1.1005", "1.0995", "1.1"}
		record.Bar.Bid = BidAskOHLC{"1.09995", "1.10045", "1.09945", "1.09995"}
		record.Bar.Ask = BidAskOHLC{"1.10005", "1.10055", "1.09955", "1.10005"}
	}
	bar := r.Records[3].Bar
	bar.Mid = BidAskOHLC{"1.1", "1.1015", "1.09975", "1.101"}
	bar.Bid = BidAskOHLC{"1.09995", "1.10145", "1.0997", "1.10095"}
	bar.Ask = BidAskOHLC{"1.10005", "1.10155", "1.0998", "1.10105"}
	r.ActivationFromT = bar.OpenT
	return r
}

func TestPaperBidAskFXCostsAndReplay(t *testing.T) {
	for _, base := range []string{"EUR", "GBP", "AUD"} {
		t.Run(base, func(t *testing.T) {
			r := fxBidAskRequest(t, base)
			history := r
			history.ActivationFromT = r.Records[3].Bar.CloseT
			if v := bidAskTestRun(t, history); v.Pending != nil || v.Position != nil || len(v.Events) != 0 {
				t.Fatal("historical breakout created an actionable event")
			}
			signal := bidAskTestRun(t, r)
			if signal.Pending == nil || signal.Pending.SignalSequence != "4" || signal.Position != nil || signal.Account.PaidFees != "0" {
				t.Fatal("closed breakout must wait for its original executable quote")
			}
			bidAskAddEntry(&r, "1.10095", "1.10105")
			r.Checkpoint = signal.Checkpoint
			filled := bidAskTestRun(t, r)
			// Ask plus 0.00001. Ten pips of stop distance plus exit slip
			// and both fees budget 0.00106 USD per base unit at risk.
			p := filled.Position
			if p == nil || p.Entry != "1.10106" || p.Quantity != "5660" || p.EntryFee != "0.1415" || filled.Account.Equity != "999.2359" {
				t.Fatalf("unexpected fill %+v account %+v", p, filled.Account)
			}
			r.Checkpoint = filled.Checkpoint
			again := bidAskTestRun(t, r)
			if len(again.Events) != 0 || !reflect.DeepEqual(again.Position, p) || again.Account != filled.Account || again.StateDigest != filled.StateDigest {
				t.Fatal("replaying a committed quote changed position or charged twice")
			}
			full := r
			full.Checkpoint = nil
			if fresh := bidAskTestRun(t, full); fresh.StateDigest != filled.StateDigest || !reflect.DeepEqual(fresh.Checkpoint, filled.Checkpoint) {
				t.Fatal("full replay disagreed with resumed entry")
			}
		})
	}
}

func TestPaperBidAskFXRejectsOtherPairReceipt(t *testing.T) {
	r := fxBidAskRequest(t, "EUR")
	r.Checkpoint = bidAskTestRun(t, fxBidAskRequest(t, "GBP")).Checkpoint
	bidAskExpectError(t, r, "PAPER_BIDASK_CHECKPOINT")
}

func TestPaperBidAskFXRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		edit       func(*PaperBidAskRequest)
	}{
		{"provider", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) { r.Product.Provider = "unverified" }},
		{"quote currency", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) {
			r.Product.Instrument = "EUR_GBP"
			r.Route.Symbol = "EURGBP"
			r.Product.PriceUnit = "GBP/EUR"
		}},
		{"other dollar pair", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) {
			r.Route.Symbol, r.Product.Instrument = "NZDUSD", "NZD_USD"
			r.Product.PriceUnit, r.Product.QuantityUnit = "USD/NZD", "NZD"
		}},
		{"instrument", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) { r.Product.Instrument = "GBP_USD" }},
		{"quantity", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) { r.Product.QuantityUnit = "lot" }},
		{"price", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) { r.Product.PriceUnit = "EUR/USD" }},
		{"ledger", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) { r.Product.AccountCurrency = "EUR" }},
		{"multiplier", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) { r.Product.Multiplier = "100000" }},
		{"timeframe", "PRODUCT_UNSUPPORTED", func(r *PaperBidAskRequest) { r.Route.Timeframe = "1h" }},
		{"missing fee", "DECIMAL", func(r *PaperBidAskRequest) { r.Economics.EntryFee = "" }},
		{"missing slippage", "DECIMAL", func(r *PaperBidAskRequest) { r.Economics.SlippageFixed = "" }},
		{"higher timeframe", "ADMISSION", func(r *PaperBidAskRequest) { r.Source += "\nfilters { higher timeframe must agree }\n" }},
		{"attestation", "IDENTITY", func(r *PaperBidAskRequest) { r.Product.AttestationDigest = "" }},
		{"dual EMA", "FAMILY_UNQUALIFIED", func(r *PaperBidAskRequest) { r.Source = strings.Replace(dualPaperSource, "XAUUSD 4h", "EURUSD 5m", 1) }},
		{"experiment", "EXPERIMENT", func(r *PaperBidAskRequest) { dualBoundExperiment(r) }},
		{"authored route", "ROUTE_UNSUPPORTED", func(r *PaperBidAskRequest) { r.Source = strings.ReplaceAll(r.Source, "EURUSD", "GBPUSD") }},
		{"incomplete", "BAR", func(r *PaperBidAskRequest) { r.Records[3].Bar.Complete = false }},
		{"wrong quote", "QUOTE", func(r *PaperBidAskRequest) {
			bidAskAddEntry(r, "1.10095", "1.10105")
			r.Records[5].Quote.Instrument = "GBP_USD"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fxBidAskRequest(t, "EUR")
			tc.edit(&r)
			result, err := RunPaperBidAsk(r)
			if err == nil || err.Error() != "PAPER_BIDASK_"+tc.code || !reflect.DeepEqual(result, PaperBidAskResult{}) {
				t.Fatalf("want atomic refusal %s, got %v with schema %q", tc.code, err, result.Schema)
			}
		})
	}
}

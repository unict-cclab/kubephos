package clustercapacity

import (
	"fmt"
	"math"
	"math/big"
	"strings"
)

// Kubernetes quantities: CPU in millicores, memory in bytes.

var quantitySuffixes = map[string]*big.Rat{
	"n": big.NewRat(1, 1_000_000_000), "u": big.NewRat(1, 1_000_000), "m": big.NewRat(1, 1000), "": big.NewRat(1, 1),
	"k": big.NewRat(1e3, 1), "M": big.NewRat(1e6, 1), "G": big.NewRat(1e9, 1), "T": big.NewRat(1e12, 1), "P": big.NewRat(1e15, 1), "E": big.NewRat(1e18, 1),
	"Ki": big.NewRat(1<<10, 1), "Mi": big.NewRat(1<<20, 1), "Gi": big.NewRat(1<<30, 1), "Ti": big.NewRat(1<<40, 1), "Pi": big.NewRat(1<<50, 1), "Ei": big.NewRat(1<<60, 1),
}

// parseQuantity reads a Kubernetes quantity such as 250m, 1.5, 512Mi or 1e9.
func parseQuantity(value string) (*big.Rat, error) {
	value = strings.TrimSpace(value)
	number, suffix := value, ""
	for _, candidate := range []string{"Ki", "Mi", "Gi", "Ti", "Pi", "Ei", "n", "u", "m", "k", "M", "G", "T", "P", "E"} {
		if strings.HasSuffix(value, candidate) && !strings.ContainsAny(value, "eE") {
			number, suffix = strings.TrimSuffix(value, candidate), candidate
			break
		}
	}
	amount, ok := new(big.Rat).SetString(number)
	if number == "" || !ok || amount.Sign() < 0 {
		return nil, fmt.Errorf("invalid quantity %q", value)
	}
	return amount.Mul(amount, quantitySuffixes[suffix]), nil
}

// ParseCPU reads a CPU quantity in millicores, rounded up as Kubernetes does.
func ParseCPU(value string) (int64, error) {
	amount, err := parseQuantity(value)
	if err != nil {
		return 0, err
	}
	return ceiling(amount.Mul(amount, big.NewRat(1000, 1))), nil
}

// ParseMemory reads a memory quantity in bytes, rounded up.
func ParseMemory(value string) (int64, error) {
	amount, err := parseQuantity(value)
	if err != nil {
		return 0, err
	}
	return ceiling(amount), nil
}

func ceiling(value *big.Rat) int64 {
	quotient, remainder := new(big.Int).QuoRem(value.Num(), value.Denom(), new(big.Int))
	if remainder.Sign() > 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return math.MaxInt64
	}
	return quotient.Int64()
}

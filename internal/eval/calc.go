package eval

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"math/big"
	"strconv"
	"strings"
)

const (
	maxExpression = 1024
	maxDepth      = 32
	maxSteps      = 128
	maxBits       = 1024
	maxExponent   = 256
)

var (
	errZero       = errors.New("division by zero")
	errExpression = errors.New("expected integer arithmetic, a comparison or pow(base, exponent)")
	errLimit      = errors.New("calculation exceeds size, depth, step or exponent limit")
)

type calculator struct {
	vars  map[string]*big.Int
	steps int
}

// Calc interprets a small subset of Go expressions. No Go code is executed.
// Comparisons are final results and cannot be used as integers.
func Calc(expr string, vars map[string]string) (string, error) {
	if len(expr) > maxExpression || len(vars) > 32 {
		return "", errLimit
	}
	if strings.Contains(expr, "//") || strings.Contains(expr, "/*") {
		return "", errExpression
	}
	c := calculator{vars: make(map[string]*big.Int, len(vars))}
	for k, v := range vars {
		if len(k) > 64 || !token.IsIdentifier(k) || k == "pow" {
			return "", errExpression
		}
		n, err := integer(v)
		if err != nil {
			return "", err
		}
		c.vars[k] = n
	}
	root, err := parser.ParseExpr(expr)
	if err != nil {
		return "", errExpression
	}
	depth := 1
	for {
		p, ok := root.(*ast.ParenExpr)
		if !ok {
			break
		}
		root = p.X
		depth++
	}
	if cmp, ok := root.(*ast.BinaryExpr); ok && comparison(cmp.Op) {
		a, err := c.eval(cmp.X, depth+1)
		if err != nil {
			return "", err
		}
		b, err := c.eval(cmp.Y, depth+1)
		if err != nil {
			return "", err
		}
		v := a.Cmp(b)
		match := map[token.Token]bool{
			token.EQL: v == 0, token.NEQ: v != 0, token.LSS: v < 0, token.LEQ: v <= 0, token.GTR: v > 0, token.GEQ: v >= 0,
		}
		return strconv.FormatBool(match[cmp.Op]), nil
	}
	n, err := c.eval(root, depth)
	if err != nil {
		return "", err
	}
	return n.String(), nil
}

func integer(s string) (*big.Int, error) {
	if len(s) > maxBits/3+2 {
		return nil, errLimit
	}
	base := 10
	if strings.HasPrefix(s, "0x") {
		base = 16
		s = s[2:]
		if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
			return nil, errExpression
		}
	}
	n, ok := new(big.Int).SetString(s, base)
	if !ok {
		return nil, errExpression
	}
	if n.BitLen() > maxBits {
		return nil, errLimit
	}
	return n, nil
}

func comparison(op token.Token) bool {
	switch op {
	case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
		return true
	}
	return false
}

func (c *calculator) eval(node ast.Expr, depth int) (*big.Int, error) {
	c.steps++
	if depth > maxDepth || c.steps > maxSteps {
		return nil, errLimit
	}
	next := func(child ast.Expr) (*big.Int, error) { return c.eval(child, depth+1) }
	switch x := node.(type) {
	case *ast.BasicLit:
		if x.Kind == token.INT {
			return integer(x.Value)
		}
	case *ast.Ident:
		if n, ok := c.vars[x.Name]; ok {
			return n, nil
		}
	case *ast.ParenExpr:
		return next(x.X)
	case *ast.UnaryExpr:
		n, err := next(x.X)
		if err != nil {
			return nil, err
		}
		switch x.Op {
		case token.ADD:
			return n, nil
		case token.SUB:
			return new(big.Int).Neg(n), nil
		}
	case *ast.CallExpr:
		name, ok := x.Fun.(*ast.Ident)
		if !ok || name.Name != "pow" || len(x.Args) != 2 || x.Ellipsis.IsValid() {
			return nil, errExpression
		}
		a, err := next(x.Args[0])
		if err != nil {
			return nil, err
		}
		b, err := next(x.Args[1])
		if err != nil {
			return nil, err
		}
		if !b.IsUint64() || b.Uint64() > maxExponent || int64(a.BitLen()-1)*b.Int64() >= maxBits {
			return nil, errLimit
		}
		return bounded(new(big.Int).Exp(a, b, nil))
	case *ast.BinaryExpr:
		a, err := next(x.X)
		if err != nil {
			return nil, err
		}
		b, err := next(x.Y)
		if err != nil {
			return nil, err
		}
		n := new(big.Int)
		switch x.Op {
		case token.ADD:
			return bounded(n.Add(a, b))
		case token.SUB:
			return bounded(n.Sub(a, b))
		case token.MUL:
			return bounded(n.Mul(a, b))
		case token.QUO, token.REM:
			if b.Sign() == 0 {
				return nil, errZero
			}
			if x.Op == token.QUO {
				return n.Quo(a, b), nil
			}
			return n.Rem(a, b), nil
		}
	}
	return nil, errExpression
}

func bounded(n *big.Int) (*big.Int, error) {
	if n.BitLen() > maxBits {
		return nil, errLimit
	}
	return n, nil
}

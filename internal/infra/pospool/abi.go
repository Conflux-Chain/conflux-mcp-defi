package pospool

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Only constant signatures from the pool adapters are encoded here.
// Each supported method takes zero or one static ABI word.
func callData(signature string, args ...[]byte) []byte {
	data := crypto.Keccak256([]byte(signature))[:4:4]
	for _, a := range args {
		data = append(data, common.LeftPadBytes(a, 32)...)
	}
	return data
}

func voteData(signature string, n uint64) []byte {
	return callData(signature, new(big.Int).SetUint64(n).Bytes())
}

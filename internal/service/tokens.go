package service

// Contract sources: docs/iterations/001-token-whitelist/whitelist.md.
var mainnetTokens = []Token{
	{Address: "0x14b2d3bc65e74dae1030eafd8ac30c533c976a9b", Name: "Wrapped Conflux", Symbol: "WCFX", Decimals: 18},
	{Address: "0xaf37e8b6c9ed7f6318979f56fc287d76c30847ff", Name: "USDT0", Symbol: "USDT0", Decimals: 6},
	{Address: "0x70bfd7f7eadf9b9827541272589a6b2bb760ae2e", Name: "AxCNH", Symbol: "AxCNH", Decimals: 6},
	{Address: "0xfe97e85d13abd9c1c33384e796f10b73905637ce", Name: "Tether USD", Symbol: "USDT", Decimals: 18},
	{Address: "0x6963efed0ab40f6c3d7bda44a05dcf1437c44372", Name: "USD Coin", Symbol: "USDC", Decimals: 18},
	{Address: "0x74eae367d018a5f29be559752e4b67d01cc6b151", Name: "Dai Stablecoin", Symbol: "DAI", Decimals: 18},
	{Address: "0xa47f43de2f9623acb395ca4905746496d2014d57", Name: "Ethereum Token", Symbol: "ETH", Decimals: 18},
	{Address: "0x1f545487c62e5acfea45dcadd9c627361d1616d8", Name: "Wrapped BTC", Symbol: "WBTC", Decimals: 18},
	{Address: "0x94bd7a37d2ce24cc597e158facaa8d601083ffec", Name: "BNB", Symbol: "BNB", Decimals: 18},
	{Address: "0x53aa2b7bead41614577ba5b636c482790c5f54c5", Name: "dForce", Symbol: "DF", Decimals: 18},
	{Address: "0x22f41abf77905f50df398f21213290597e7414dd", Name: "Swappi Token", Symbol: "PPI", Decimals: 18},
	{Address: "0xa11ad495c3bf53c19368313a894ba49bc26e7f92", Name: "PoS Compound CFX", Symbol: "cCFX", Decimals: 18},
	{Address: "0xacc6efbe554397b741baadecf0120780b858f5f4", Name: "XAUt0", Symbol: "XAUt0", Decimals: 6},
	{Address: "0x889138644274a7dc602f25a7e7d53ff40e6d0091", Name: "X nucleon CFX", Symbol: "xCFX", Decimals: 18},
	{Address: "0x1858a8d367e69cd9e23d0da4169885a47f05f1be", Name: "Shui CFX", Symbol: "sCFX", Decimals: 18},
	{Address: "0xfe197e7968807b311d476915db585831b43a7e3b", Name: "Nucleon Governance Token", Symbol: "NUT", Decimals: 18},
	{Address: "0x905f2202003453006eaf975699545f2e909079b8", Name: "ABC PoS Pool", Symbol: "ABC", Decimals: 18},
}

var testnetTokens = []Token{
	{Address: "0x2ed3dddae5b2f321af0806181fbfa6d049be47d8", Name: "Wrapped CFX", Symbol: "WCFX", Decimals: 18},
	{Address: "0x05d714465e24b7639a31eeb57d37396f889df725", Name: "USDT0", Symbol: "USDT0", Decimals: 6},
	{Address: "0x7d682e65efc5c13bf4e394b8f376c48e6bae0355", Name: "Faucet USDT", Symbol: "USDT", Decimals: 18},
	{Address: "0x349298b0e20df67defd6efb8f3170cf4a32722ef", Name: "USDC", Symbol: "USDC", Decimals: 18, Description: "测试网 USDC，收录于 Fluent 代币列表。"},
	{Address: "0xfbef97434ffd0587e5a1c88efd5f7bdc405ba6fa", Name: "USDC", Symbol: "USDC", Decimals: 18, Description: "测试网 USDC，收录于 Venus 的 eSpace 配置。"},
	{Address: "0xcc980c6f5010bca11fa1e3ec9ade8ce07ec13a00", Name: "AxCNH0", Symbol: "AxCNH0", Decimals: 18},
	{Address: "0xcd71270f82f319e0498ff98af8269c3f0d547c65", Name: "Faucet ETH", Symbol: "ETH", Decimals: 18},
	{Address: "0x54593e02c39aeff52b166bd036797d2b1478de8d", Name: "Faucet BTC", Symbol: "BTC", Decimals: 18},
	{Address: "0xc229b45761c0f960a8d6cd4f770e7065528d150a", Name: "Conflux Faucet Token", Symbol: "CFT", Decimals: 18},
	{Address: "0xda49fdf62164fc7a4e3ce786c984bf76cb4f4498", Name: "Evm Faucet Token", Symbol: "EFT", Decimals: 18},
	{Address: "0x2eeb7e2b0248ac9b3bff5f3a1aa3ad06ef7e675d", Name: "conflux USDT", Symbol: "cUSDT", Decimals: 18},
	{Address: "0x26aee1dee904c9d20bf6828950633174223d5216", Name: "conflux ETH", Symbol: "cETH", Decimals: 18},
}

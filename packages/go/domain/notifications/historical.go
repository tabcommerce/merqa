package notifications

// SHA-256 of subject + NUL + HTML, obtained from Defaults() in each historical
// template revision through the included-tax label of the order summary. Before changing a built-in,
// retain the outgoing pair here so switch-only saves keep following the defaults.
var historicalEnglish = map[string]map[string]bool{
	"customer_code": {
		"9d6c92ed60d0dfcbd36c2ce3ecbbb552e450c50516030d13acbcaba76047562b": true, // Before the dedicated sign-in footer.
	},
	"new_order": {
		"7693d9bc8235f39bcd87150e15a6f74146d02eeb8a80048c668037bd10bd5a57": true, // de3b09c45
		"3227ae326fd0b77db0718b5589d1ab00a0d906749dca484c6fe26c7c757c01c1": true, // 14407e383, before the included-tax label
	},
	"customer_cancelled_order": {
		"6667da67297793aef4b332641e28282d9aa705c5259f984c682c2d1745286762": true, // 744b3a21e
		"2a67515ea67eb715491cc4266fa8800c1fe3d1e001b6f10784bab079a0c354d7": true, // 14407e383, before the included-tax label
	},
	"customer_failed_order": {
		"8a13579bdcb873c75a575d37e0ed0abd2708482a693c93f4de2bcdb351735e08": true, // 744b3a21e
		"a0ac760dcc58945f529366557d0ed16af12cd93b8fa1a089f54123c3d88613ee": true, // e3f3b86c0
		"cc8e6a32ac9f79c58df7ced222399e64dd58636a01ba4a6683f88dd6bb323bd9": true, // b5adb8cd7
		"11100322278ee92afc83e89194e1636e889abd03439d7860cb1f97c360f5bb7b": true, // 14407e383, before the included-tax label
	},
	"customer_on_hold_order": {
		"d4e795f6582dfa9254c924bf27bf00362971ba42e3713ad050015aca320ff07b": true, // 744b3a21e
		"1c85f562dab78853752f3cbae1c34169772838ddf7fdc487b4ea10814cbcbbda": true, // a45bf4665
		"5212129390d86956d3730d55dd89bb38ab78eaa954f4c0638e907a248b1e5371": true, // 98a15ed9e
		"242ffe1c890333aaf278acc3ff00df5cdbb442b2c21d10fe2758b9b6c9ac7ba5": true, // e3f3b86c0
		"7ef3f96bc1784fbd245b7881ccd30b042890cfbfa62f6dfff80c3bf01510b8cc": true, // a8e454c39
		"ef9256e01f0fe40c602dbb6c9d5fc442855f26ee9bbcddb3e2b5b878f94e3967": true, // 50103e92e
		"616f978bed5d9d155da51b12a75aba2744588c722860135521291a1c71c24f2d": true, // 14407e383, before the included-tax label
	},
	"customer_processing_order": {
		"d23a7f16703ea5c7e086ac5e6101f4d72f613f6d7314806484cd664f8291ca1f": true, // 744b3a21e
		"bcfd2cba7ad7b55a45b8804be80343dc8fc582b6c5ffa21ccc18b52eda9be10d": true, // a45bf4665
		"50dd1c7d62c5e9bd460e02f27e631c7d7f939c98f8128012d49173174abe309d": true, // 98a15ed9e
		"0a30a8cf4de11f7157bbb67c640dd99d33b5d1282d9416296ce7a6e08b465eab": true, // e3f3b86c0
		"9f07f45c0a98055f3b72a072c99c6867f4ee8fa5265beb9bddf69c078de145d3": true, // a8e454c39
		"54dc7fcfb3af9c79e83a0bec73eaf4d31a9937a790e7f0b35874801843d24470": true, // 50103e92e
		"7cd87572c239ddab04ae0b780c8921afe0a640c5dcb6d33ed2169af856ac27f7": true, // 14407e383, before the included-tax label
	},
	"customer_completed_order": {
		"effc3e9c03ec361c8bc067fc1c4e646e961220a17b226a97fd0c032424c12cd1": true, // 744b3a21e
		"9d04de52c724b342e8d8c1bb53739e6be7981146dab0b637623289819fe7eabb": true, // a45bf4665
		"a49eb40a383d5d44d89a03ce22c3a36e53195fe8ab10b47e9fa1f7f880c7044c": true, // a8e454c39
		"6303a092b3353d5fd34986e3fb78149453f7a2033c40b87086a8d711b4227633": true, // 14407e383, before the included-tax label
	},
	"customer_refunded_order": {
		"450d975053d23e120051c99d006ed4468da31bdb3c2473c8a762b24cf4bdbc16": true, // 744b3a21e
		"f460c658d566d00b0b4ce18d0871c41ec09c179a600d654a38dfd7f171753631": true, // 14407e383, before the included-tax label
	},
	"customer_invoice": {
		"3a22bde8e296fef3a1c7f733d934e35d5ade88b4ac56c4231e561cc68ce6d0eb": true, // 744b3a21e
		"cd1dbafe484774a37c909e68aa373e8964108eda43c0de59a0f999d5b026bb07": true, // b03378262
		"c62f9846a0f53aa28d64f917f23cb65a010871382e96a8830f20931e8eaef5dc": true, // 50103e92e
		"c1c0909a4d45ccbec4111fed427f5bdcadc2ebd80ce868cb0f4cfd4bfa12423c": true, // 14407e383, before the included-tax label
	},
	"customer_note": {
		"002275d3fa9db193e0c974acf2881813a81e034da6219ab9d76da2a8240f3841": true, // 744b3a21e
		"c28eeb19dd1bc158b0d8165aecba024173d306d7d49ce67f9fa0d3d4e9db0aa4": true, // 14407e383, before the included-tax label
	},
	"customer_fulfillment_created": {
		"fef7a75be24237763513d0fc9a84755eb5774dabaf547a42adc4d0e7b4a381ee": true, // 744b3a21e
		"eb899cf5f793e35c74e975c608515faacfbb1b27e26dcc095eef0a3655fd13f0": true, // 50103e92e
		"06175bd92b87a245d7350bb18778e1172ec8dc14371570d5a65382dd03d55781": true, // 14407e383, before the included-tax label
	},
	"customer_fulfillment_updated": {
		"6ed6602283d7c8d8c0236181b2cd695c841490575862b636349e191af8ba16a8": true, // 744b3a21e
		"01ff1eabcb81f62b950e39bf0da2af86a5987746bce0a7fc9cde88129ba8337b": true, // 14407e383, before the included-tax label
	},
	"customer_fulfillment_deleted": {
		"60b4cfe730f765b3dd41a85b8850aac5f95409a998a3657e4c97adff87de37da": true, // 744b3a21e
		"8ee9a9027990bc5a5cc69f9e61b63086f5d2d659ed42c117b01f2447edd21ab4": true, // 14407e383, before the included-tax label
	},
	"customer_withdrawal": {
		"8b33d4326bad008f1b31ebb5218bc1f307e8a616daa753507fe0e1f67ccada56": true, // a8e454c39
	},
}

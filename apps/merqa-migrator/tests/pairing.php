<?php
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH', __DIR__);
require __DIR__.'/SourceFixture.php';
$dir = sys_get_temp_dir().'/merqa-'.bin2hex(random_bytes(12));
mkdir($dir, 0700);
putenv('MERQA_MIGRATOR_NONCE_DIR='.$dir);
define('AUTH_KEY',bin2hex(random_bytes(32)));
$key = sodium_crypto_sign_keypair();
putenv('MERQA_MIGRATOR_PUBLIC_KEY='.base64_encode(sodium_crypto_sign_publickey($key)));
class WP_Error { public function __construct(public $code, $message, $data) {} }
class WP_REST_Request {
    public $headers = [];
    public $route = '/merqa-migrator/v1/export/products';
    public $body = '{"cursor":0}';
    public function get_header($k) { return $this->headers[$k] ?? ''; }
    public function get_json_params() { return json_decode($this->body,true); }
    public function get_body() { return $this->body; }
    public function get_route() { return $this->route; }
    public function get_method() { return 'POST'; }
    public function get_query_params() { return []; }
    public function is_json_content_type() { return true; }
}
function add_filter($hook,$filter,$prio) { global $guard; $guard=$filter; }
function remove_filter($hook,$filter,$prio) { global $guard; $guard=null; }
function add_action($name,$callback) { if ($name==='rest_api_init') $callback(); }
function register_rest_route($namespace,$route,$spec) { global $routes; $routes[$route]=$spec; }
require dirname(__DIR__).'/merqa-migrator.php';
use Merqa\Migrator\Pairing;
$r = new WP_REST_Request;
$sign = function ($time) use ($key,$r) {
    $nonce = bin2hex(random_bytes(16));
    $r->headers = ['x_merqa_timestamp'=>(string)$time,'x_merqa_nonce'=>$nonce,
        'x_merqa_signature'=>base64_encode(sodium_crypto_sign_detached(implode("\n", [
            'merqa-migrator-v1','POST',$r->get_route(),$time,$nonce,hash('sha256',$r->body)
        ]), sodium_crypto_sign_secretkey($key)))];
};
try {
    $sign(time()-301);
    check(Pairing::verify($r) instanceof WP_Error, 'stale request');
    $sign(time());
    $r->body .= ' ';
    check(Pairing::verify($r) instanceof WP_Error, 'tampered body');
    $sign(time());
    check(Pairing::verify($r) === true, 'standalone signature');
    check(Pairing::claim($r) === true, 'first request');
    check(Pairing::claim($r) instanceof WP_Error, 'replay');
    $blocked=Merqa\Migrator\withReadQueries(static function () {
        global $guard;
        $guard('UPDATE fixture SET value=1');
    });
    check($blocked instanceof WP_Error && $guard===null,'indirect write refused and guard removed');
    $spec=end($routes);
    $sign(time());
    check(($spec['permission_callback'])($r)===true,'registered permission callback');
    check(($spec['callback'])($r)->code==='invalid_page','signed invalid export page');
    check(($spec['callback'])($r)->code==='nonce_rejected','registered callback guards replay');
    $r->route='/merqa-migrator/v1/export/orders';
    check(Pairing::verify($r) instanceof WP_Error,'route bound');
    putenv('MERQA_MIGRATOR_PUBLIC_KEY');
    check(Pairing::verify($r) instanceof WP_Error,'unpaired native reader');
    class FixtureBridgeAuth { static function verify($r) { return true; } }
    class_alias(FixtureBridgeAuth::class,'Merqa\BridgeV2\Auth');
    check(Pairing::verify($r) instanceof WP_Error,'legacy pairing cannot read orders');
    $r->route='/merqa-migrator/v1/page';
    check(Pairing::verify($r)===true,'legacy preview compatibility');
    putenv('MERQA_MIGRATOR_NONCE_DIR');
    check(Pairing::claim($r)===true && Pairing::claim($r) instanceof WP_Error,'legacy guard without configuration');
    define('WP_UNINSTALL_PLUGIN','merqa-migrator/merqa-migrator.php');
    require dirname(__DIR__).'/uninstall.php';
    check(!is_dir(Pairing::legacyDirectory()),'legacy nonce cleanup');
} finally {
    foreach (glob($dir.'/*') as $path) unlink($path);
    rmdir($dir);
}

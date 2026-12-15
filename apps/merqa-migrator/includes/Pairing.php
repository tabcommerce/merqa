<?php
namespace Merqa\Migrator;

use Merqa\BridgeV2\Auth;
use WP_Error;
use WP_REST_Request;

defined('ABSPATH') || exit;

final class Pairing
{
    private static function config(string $name): string
    {
        return (string)(defined($name) ? constant($name) : getenv($name));
    }

    public static function verify(WP_REST_Request $request): bool|WP_Error
    {
        $key = self::config('MERQA_MIGRATOR_PUBLIC_KEY');
        if ($key === '' && $request->get_route() === '/merqa-migrator/v1/page' && class_exists(Auth::class)) {
            return Auth::verify($request);
        }
        $bad = new WP_Error('invalid_signature', 'Invalid signed request.', ['status'=>401]);
        $time = (string)$request->get_header('x_merqa_timestamp');
        $nonce = (string)$request->get_header('x_merqa_nonce');
        $key = base64_decode($key, true);
        $signature = base64_decode((string)$request->get_header('x_merqa_signature'), true);
        $query = $request->get_query_params();
        unset($query['rest_route']);
        if ($query || $request->get_method() !== 'POST' || !$request->is_json_content_type()
            || !ctype_digit($time) || abs(time() - (int)$time) > 300 || !preg_match('/^[a-f0-9]{32}$/D', $nonce)
            || !function_exists('sodium_crypto_sign_verify_detached') || strlen((string)$key) !== 32
            || strlen((string)$signature) !== 64) return $bad;
        $bytes = implode("\n", ['merqa-migrator-v1','POST',$request->get_route(),$time,$nonce,hash('sha256',$request->get_body())]);
        return sodium_crypto_sign_verify_detached($signature,$bytes,$key) ? true : $bad;
    }

    public static function legacyDirectory(): ?string
    {
        if (!defined('AUTH_KEY') || strlen(AUTH_KEY)<32 || AUTH_KEY==='put your unique phrase here') return null;
        return rtrim(sys_get_temp_dir(),DIRECTORY_SEPARATOR).'/merqa-replay-'.hash_hmac('sha256',ABSPATH,AUTH_KEY);
    }

    public static function claim(WP_REST_Request $request): bool|WP_Error
    {
        // Exclusive creation works across PHP workers. Keep claims until the owner
        // retires this pairing, including across web server restarts.
        $dir = self::config('MERQA_MIGRATOR_NONCE_DIR');
        if ($dir==='' && self::config('MERQA_MIGRATOR_PUBLIC_KEY')==='' && $request->get_route()==='/merqa-migrator/v1/page') {
            $dir=self::legacyDirectory();
            if ($dir!==null && !is_dir($dir)) @mkdir($dir,0700);
        }
        if (!$dir || is_link($dir) || !is_dir($dir) || (fileperms($dir) & 0077) !== 0) {
            return new WP_Error('guard_unavailable','Replay guard unavailable.', ['status'=>503]);
        }
        $path = $dir.'/'.hash('sha256',(string)$request->get_header('x_merqa_nonce'));
        $file = @fopen($path,'x');
        if (!$file) return new WP_Error('nonce_rejected','Request nonce unavailable.', ['status'=>409]);
        fclose($file);
        return true;
    }
}

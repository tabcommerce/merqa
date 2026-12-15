<?php
/**
 * Plugin Name: Merqa Migrator
 * Description: Temporary read-only source adapter for a paired Merqa store.
 * Version: 0.1.0
 * Requires PHP: 8.1
 * License: GPLv2 or later
 */
namespace Merqa\Migrator;


use WP_Error;
use WP_REST_Request;
use WP_REST_Response;

defined('ABSPATH') || exit;
require_once __DIR__.'/includes/Redirection.php';

function page(WP_REST_Request $request): WP_REST_Response|WP_Error
{
    $in = $request->get_json_params();
    $uuid = '/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/D';
    $keys = ['source_id','run','module','source','scopes','after','upper','first'];
    $redirects = ($in['module'] ?? null) === 'redirects';
    $rank = $redirects && ($in['source'] ?? null) === 'rank-math-redirections';
    $seo = ($in['module'] ?? null) === 'search-listings' && in_array($in['source'] ?? null,['yoast','rank-math'],true);
    $wpml = ($in['module'] ?? null) === 'translations' && ($in['source'] ?? null) === 'wpml';
    $reviews = ($in['module'] ?? null) === 'review-details' && in_array($in['source'] ?? null,['site-reviews','reviews-pro'],true);
    $details = ($in['module'] ?? null) === 'review-details' && in_array($in['source'] ?? null,['cusrev','villatheme','yith'],true);
    // Small whole inventories, paged by ordinal.
    $inventory = ($in['source'] ?? null) === 'plugins' && in_array($in['module'] ?? null,['tracking-ids','google-offer-ids'],true);
    $openTitles = ($in['open_review_titles'] ?? null) === true;
    if ($details && $in['source'] === 'cusrev' && isset($in['upper']) && $openTitles) $keys[] = 'open_review_titles';
    if (($rank || $seo || $wpml || $details) && array_key_exists('position',$in)) $keys[] = 'position';
    if ($seo && isset($in['upper'])) $keys[] = 'term_upper';
    $wpmlHigh = 0;
    if ($wpml && isset($in['upper'])) {
        $keys[] = 'wpml_bounds';
        $bounds = $in['wpml_bounds'] ?? null;
        if (!is_array($bounds) || count($bounds)!==3 || array_diff(['strings','prices','settings'],array_keys($bounds))
            || count(array_filter($bounds,'is_int'))!==3 || min($bounds)<0 || $bounds['settings']>17578) {
            return new WP_Error('invalid_page','Invalid source bounds.', ['status'=>422]);
        }
        $wpmlHigh = max($bounds);
    }
    $termUpper = $in['term_upper'] ?? null;
    $position = $in['position'] ?? 0;
    $query = $request->get_query_params();
    unset($query['rest_route']);
    if ($query || !is_array($in) || array_diff($keys,array_keys($in)) || array_diff(array_keys($in),$keys)
        || !is_string($in['source_id']) || !preg_match($uuid,$in['source_id']) || !is_string($in['run']) || !preg_match($uuid,$in['run'])
        || !($reviews || $details || $inventory || $wpml || $seo || $rank || ($redirects && $in['source'] === 'redirection')) || $in['scopes'] !== ['imports.read','imports.write']
        || ($reviews && $in['source']==='reviews-pro' && $in['upper']!==null && $in['upper']!==1)
        || (array_key_exists('position',$in) && (!is_int($position) || $position<=0 || !$in['after'] || (($seo || $details) && $position>8) || ($wpml && $position>9)))
        || !is_int($in['first']) || $in['first'] < 1 || $in['first'] > 50 || !is_int($in['after']) || $in['after'] < 0
        || ($seo && isset($in['upper']) && (!is_int($termUpper) || $termUpper<0))
        || ($in['upper'] === null ? $in['after'] !== 0 : !is_int($in['upper']) || $in['upper']<0 || max($in['upper'],$termUpper??0,$wpmlHigh)<$in['after'])) {
        return new WP_Error('invalid_page','Invalid source page.', ['status'=>422]);
    }
    try {
        if ($reviews) {
            require_once __DIR__.'/includes/ReviewInventory.php';
            $data = ReviewInventory::page($in['source'],$in['after'],$in['upper'],$in['first']);
        } elseif ($details) {
            require_once __DIR__.'/includes/ReviewDetails.php';
            $data = ReviewDetails::page($in['source'],$in['after'],$position,$in['upper'],$in['first'],$openTitles);
        } elseif ($inventory) {
            require_once __DIR__.'/includes/Inventory.php';
            require_once __DIR__.'/includes/'.($in['module']==='tracking-ids' ? 'Tracking' : 'FeedIds').'.php';
            $data = $in['module']==='tracking-ids' ? Tracking::page($in['after'],$in['upper'],$in['first']) : FeedIds::page($in['after'],$in['upper'],$in['first']);
        } elseif ($wpml) {
            require_once __DIR__.'/includes/WPML.php';
            $data = WPML::page($in['after'],$position,$in['upper'],$in['wpml_bounds']??null,$in['first']);
        } elseif ($seo) {
            require_once __DIR__.'/includes/SearchListings.php';
            $data = SearchListings::page($in['source'],$in['after'],$position,$in['upper'],$termUpper,$in['first']);
        } elseif ($rank) {
            require_once __DIR__.'/includes/RankMathRedirects.php';
            $data = RankMathRedirects::page($in['after'],$position,$in['upper'],$in['first']);
        } else {
            $data = Redirection::page($in['after'],$in['upper'],$in['first']);
        }
    } catch (\RuntimeException $e) {
        $code = in_array($e->getMessage(),['source_missing','unreadable_source','source_changed'],true) ? $e->getMessage() : 'source_unavailable';
        return new WP_Error($code,'Source page unavailable.', ['status'=>503]);
    }
    return new WP_REST_Response(['request'=>$in, 'page'=>$data],200,['Cache-Control'=>'private, no-store']);
}

require_once __DIR__.'/includes/Pairing.php';
require_once __DIR__.'/includes/Export.php';

// Permalink, attachment and SEO resolvers can call third-party WordPress hooks.
// Refuse incidental writes from those hooks before wpdb sends them to MySQL.
function withReadQueries(callable $read): mixed
{
    $guard = static function (string $sql): string {
        if (!preg_match('/^\s*(?:SELECT|SHOW)\b/i',$sql)) throw new \RuntimeException('source_write_refused');
        return $sql;
    };
    add_filter('query',$guard,PHP_INT_MAX);
    try {
        return $read();
    } catch (\RuntimeException $error) {
        return new WP_Error('source_unavailable','Source read unavailable.', ['status'=>503]);
    } finally {
        remove_filter('query',$guard,PHP_INT_MAX);
    }
}

add_action('rest_api_init', static function (): void {
    foreach (['/page'=>'page', '/export/(?P<resource>'.implode('|',array_keys(Export::READERS)).')'=>'export'] as $route=>$action) {
        register_rest_route('merqa-migrator/v1',$route,[
            'methods'=>'POST', 'permission_callback'=>static fn(WP_REST_Request $request) => withReadQueries(static fn() => Pairing::verify($request)),
            'callback'=>static function (WP_REST_Request $request) use ($action) {
                $claim = Pairing::claim($request);
                if ($claim !== true) return $claim;
                return withReadQueries(static fn() => $action === 'page' ? page($request) : Export::handle($request));
            },
        ]);
    }
});

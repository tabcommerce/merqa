<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

final class Export
{
    const READERS = ['products'=>'Catalog','variations'=>'Catalog','terms'=>'Catalog','media'=>'Media',
        'customers'=>'Customers','orders'=>'Orders','reviews'=>'NativeReviews','content'=>'ContentPages','translations'=>'WPML',
        'redirection'=>'Redirection','rankmath_redirects'=>'RankMathRedirects'];

    public static function handle(\WP_REST_Request $request): \WP_REST_Response|\WP_Error
    {
        $in = $request->get_json_params();
        if (!is_array($in) || array_diff(array_keys($in),['cursor','page_size'])
            || !is_int($in['cursor'] ?? null) || $in['cursor'] < 0
            || !is_int($in['page_size'] ?? null) || $in['page_size'] < 1 || $in['page_size'] > 50) {
            return new \WP_Error('invalid_page','Invalid source page.', ['status'=>422]);
        }
        try {
            $data = self::read($request->get_url_params()['resource'],$in['cursor'],$in['page_size']);
            return new \WP_REST_Response($data,200,['Cache-Control'=>'private, no-store']);
        } catch (\RuntimeException $e) {
            return new \WP_Error('source_unavailable','Source page unavailable.', ['status'=>503]);
        }
    }

    public static function read(string $kind,int $cursor,int $size): array
    {
        $name = self::READERS[$kind];
        require_once __DIR__.'/'.$name.'.php';
        $class = __NAMESPACE__.'\\'.$name;
        if ($kind==='redirection' || $kind==='rankmath_redirects') {
            return self::redirectPage($kind,$cursor,$size);
        }
        $rows = $kind==='translations' ? WPML::rowsForImport($cursor,$size) : $class::rows($kind,$cursor,$size);
        if ($rows && in_array($kind,['products','content','terms'],true)) {
            require_once __DIR__.'/WPML.php';
            WPML::markTranslated($kind,$rows);
        }
        return ['items'=>$rows,'cursor'=>$rows ? (int)end($rows)['id'] : $cursor,'done'=>count($rows)<$size];
    }

    private static function redirectPage(string $kind,int $cursor,int $size): array
    {
        // A Rank Math rule holds multiple patterns in a bounded 64 KiB cell.
        // Store its row ID and one-based pattern index in the integer export cursor.
        $stride=65536;
        $rank=$kind==='rankmath_redirects';
        $page=$rank
            ? RankMathRedirects::page(intdiv($cursor,$stride),$cursor%$stride,null,$size)
            : Redirection::page($cursor,null,$size);
        $items=[];
        foreach ($page['items'] as $candidate) {
            if ($rank) {
                [$row,$position]=array_map('intval',explode(':',$candidate['key']));
                if ($row>intdiv(PHP_INT_MAX-$stride,$stride) || $position>=$stride) throw new \RuntimeException('cursor_overflow');
                $id=$row*$stride+$position;
            } else {
                $id=(int)$candidate['key'];
            }
            $items[]=['id'=>$id,'skip'=>$candidate['reason']]+($candidate['value'] ?? []);
        }
        return ['items'=>$items,'cursor'=>$items ? end($items)['id'] : $cursor,'done'=>$page['done']];
    }

    public static function rows(string $sql,...$args): array
    {
        global $wpdb;
        $rows = $wpdb->get_results($args ? $wpdb->prepare($sql,...$args) : $sql, ARRAY_A);
        if (!is_array($rows) || $wpdb->last_error !== '') throw new \RuntimeException('source_unavailable');
        return $rows;
    }

    // Only named source fields may leave the reader. Refuse ambiguous values.
    public static function meta(string $table,string $foreign,int $id,array $keys): array
    {
        $slots = implode(',',array_fill(0,count($keys),'%s'));
        $rows = self::rows("SELECT meta_key,meta_value FROM `$table` WHERE $foreign=%d AND meta_key IN ($slots) LIMIT %d",
            $id,...array_merge($keys,[count($keys)+1]));
        $result=[];
        foreach ($rows as $row) {
            $key=$row['meta_key'];
            if (array_key_exists($key,$result)) throw new \RuntimeException('ambiguous_metadata');
            $result[$key]=$row['meta_value'];
        }
        return $result;
    }

    public const SEO = ['_yoast_wpseo_title','_yoast_wpseo_metadesc','_yoast_wpseo_canonical','_yoast_wpseo_meta-robots-noindex',
        'rank_math_title','rank_math_description','rank_math_canonical_url','rank_math_robots'];

    public static function path($url): ?string
    {
        if (!is_string($url) || $url==='') return null;
        $path=parse_url($url,PHP_URL_PATH) ?: '/';
        $query=parse_url($url,PHP_URL_QUERY);
        return $path.($query ? '?'.$query : '');
    }

    public static function decoded($raw): array
    {
        if ($raw === null || $raw === '') return [];
        $value=@unserialize($raw,['allowed_classes'=>false,'max_depth'=>16]);
        if (!is_array($value)) throw new \RuntimeException('unreadable_source');
        return $value;
    }
}

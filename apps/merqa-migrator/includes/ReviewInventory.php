<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

/** These sources cannot identify a native Woo review. Never select review content. */
final class ReviewInventory
{
    public static function page(string $source, int $after, ?int $upper, int $first): array
    {
        global $wpdb;
        $result=['after'=>$after,'upper'=>$upper??0,'items'=>[],'done'=>true,'reason'=>''];
        $missing=static function () use ($result,$upper) {
            if ($upper!==null) throw new \RuntimeException('source_missing');
            return ['reason'=>'source_missing']+$result;
        };
        if ($source==='reviews-pro') {
            if (!function_exists('get_plugins')) require_once ABSPATH.'wp-admin/includes/plugin.php';
            $header=get_plugins()['woocommerce-product-reviews-pro/woocommerce-product-reviews-pro.php']??null;
            if ($header===null) return $missing();
            $result['upper']=$upper??1;
            if ($after===0 && $result['upper']===1) {
                $result['after']=1;
                $result['items'][]=['key'=>'plugin:1','field'=>'schema','reason'=>'unsupported','version'=>hash('sha256','reviews-pro:'.($header['Version']??''))];
            }
            return $result;
        }

        $ratings=$wpdb->prefix.'glsr_ratings'; $assigned=$wpdb->prefix.'glsr_assigned_posts';
        $found=[];
        foreach ([$ratings,$assigned] as $table) {
            $found[]=$wpdb->get_var($wpdb->prepare('SHOW TABLES LIKE %s',$wpdb->esc_like($table)))===$table;
            if ($wpdb->last_error!=='') throw new \RuntimeException('source_unavailable');
        }
        if (!$found[0] && !$found[1]) return $missing();
        if (!$found[0] || !$found[1]) throw new \RuntimeException('source_missing');
        $from="FROM $wpdb->posts s WHERE s.post_type='site-review' AND EXISTS (
            SELECT 1 FROM `$ratings` r JOIN `$assigned` a ON a.rating_id=r.ID JOIN $wpdb->posts p ON p.ID=a.post_id
            WHERE r.review_id=s.ID AND p.post_type='product')";
        if ($upper===null) {
            $result['upper']=(int)$wpdb->get_var("SELECT MAX(s.ID) $from");
            if ($wpdb->last_error!=='') throw new \RuntimeException('unreadable_source');
        }
        $rows=$wpdb->get_results($wpdb->prepare("SELECT s.ID $from AND s.ID>%d AND s.ID<=%d ORDER BY s.ID LIMIT %d",$after,$result['upper'],$first),ARRAY_A);
        if ($wpdb->last_error!=='' || !is_array($rows)) throw new \RuntimeException('unreadable_source');
        foreach ($rows as $r) {
            $result['after']=(int)$r['ID'];
            $item=['key'=>'site_review:'.$r['ID'],'field'=>'record','reason'=>'review_file_import'];
            $item['version']=hash('sha256',json_encode($item,JSON_THROW_ON_ERROR));
            $result['items'][]=$item;
        }
        $result['done']=count($rows)<$first || $result['after']===$result['upper'];
        return $result;
    }
}

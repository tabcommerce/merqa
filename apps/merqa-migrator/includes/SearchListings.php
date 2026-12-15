<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

final class SearchListings
{
    private const FIELDS = ['title','description','noindex','canonical'];
    private const YOAST = ['_yoast_wpseo_title','_yoast_wpseo_metadesc','_yoast_wpseo_meta-robots-noindex','_yoast_wpseo_canonical'];
    private const RANK = ['rank_math_title','rank_math_description','rank_math_robots','rank_math_canonical_url'];
    private const TAX = ['wpseo_title','wpseo_desc','wpseo_noindex','wpseo_canonical'];
    private const VARIABLE = '/%%[^%]+%%|%[a-z_][\w:-]*(?:\([^%]*\))?%/i';

    private static function rows(string $sql): array
    {
        global $wpdb;
        $rows = $wpdb->get_results($sql, ARRAY_A);
        if ($wpdb->last_error !== '' || !is_array($rows)) throw new \RuntimeException('source_unavailable');
        return $rows;
    }

    private static function metadata(string $source, bool $terms, int $after, int $position, ?int &$upper, int $limit, bool &$present): array
    {
        global $wpdb;
        $keys = $source==='yoast' ? self::YOAST : self::RANK;
        $table = $terms ? $wpdb->termmeta : $wpdb->postmeta;
        $owner = $terms ? 'term_id' : 'post_id';
        $kind = $terms ? 't.taxonomy' : 'p.post_type';
        $from = $terms ? "FROM $table m JOIN $wpdb->term_taxonomy t ON t.term_id=m.term_id WHERE t.taxonomy='product_cat'"
            : "FROM $table m JOIN $wpdb->posts p ON p.ID=m.post_id WHERE p.post_type IN ('product','page','post')";
        $from .= $wpdb->prepare(' AND m.meta_key IN (%s,%s,%s,%s)', ...$keys);
        if ($upper === null) $upper = (int)self::rows("SELECT MAX(m.$owner) AS hi $from")[0]['hi'];
        $slot = 'CASE m.meta_key';
        foreach ($keys as $i=>$key) $slot .= $wpdb->prepare(' WHEN %s THEN %d',$key,$i+($terms?5:1));
        $slot .= ' END';
        // Compare stable slots, not offsets among currently populated fields.
        $rows = self::rows($wpdb->prepare("SELECT m.$owner AS id,$kind AS kind,$slot AS slot,
            CASE WHEN OCTET_LENGTH(m.meta_value)<=4096 THEN m.meta_value END AS raw_value $from
            AND m.$owner<=%d AND (m.$owner>%d OR (m.$owner=%d AND $slot>%d))
            AND NOT EXISTS (SELECT 1 FROM $table older WHERE older.$owner=m.$owner AND older.meta_key=m.meta_key AND older.meta_id<m.meta_id)
            ORDER BY m.$owner,slot LIMIT %d",$upper,$after,$after,$position ?: 8,$limit));
        if (!$present) $present = (bool)$rows || (bool)self::rows("SELECT 1 $from LIMIT 1");
        return $rows;
    }

    private static function categories(int $after, int $position, ?int &$upper, int $limit, bool &$present): array
    {
        global $wpdb;
        $opt = self::rows("SELECT CASE WHEN OCTET_LENGTH(option_value)<=4194304 THEN option_value END AS raw_value
            FROM $wpdb->options WHERE option_name='wpseo_taxonomy_meta'");
        if (!$opt) {
            if ($upper>0) throw new \RuntimeException('source_missing');
            $upper = 0;
            return [];
        }
        $present = true;
        $map = @unserialize((string)$opt[0]['raw_value'],['allowed_classes'=>false,'max_depth'=>8]);
        if (!is_array($map) || (array_key_exists('product_cat',$map) && !is_array($map['product_cat']))) throw new \RuntimeException('unreadable_source');
        $cats = $map['product_cat'] ?? [];
        foreach ($cats as $id=>$_) if (!is_int($id) || $id<=0) throw new \RuntimeException('unreadable_source');
        ksort($cats,SORT_NUMERIC);
        $upper ??= array_key_last($cats) ?? 0;
        $rows = [];
        foreach ($cats as $id=>$values) {
            if ($id>$upper) break;
            if ($id<$after || ($id===$after && !$position)) continue;
            foreach (self::TAX as $i=>$key) {
                $slot = $i+5;
                if ($id===$after && $slot<=$position) continue;
                if (is_array($values) ? !array_key_exists($key,$values) : $i!==0) continue;
                $rows[] = ['id'=>$id,'kind'=>'product_cat','slot'=>$slot,'raw_value'=>is_array($values)?$values[$key]:null];
                if (count($rows)===$limit) break 2;
            }
        }
        if ($rows) {
            $ids = implode(',',array_unique(array_column($rows,'id')));
            $found = array_column(self::rows("SELECT term_id FROM $wpdb->term_taxonomy WHERE taxonomy='product_cat' AND term_id IN ($ids)"),'term_id','term_id');
            foreach ($rows as &$r) if (!isset($found[$r['id']])) $r['reason'] = 'source_removed';
        }
        return $rows;
    }

    public static function page(string $source, int $after, int $position, ?int $upper, ?int $termUpper, int $first): array
    {
        $initial = $upper===null;
        $present = $source==='yoast' ? defined('WPSEO_VERSION') || is_file(WP_PLUGIN_DIR.'/wordpress-seo/wp-seo.php')
            : defined('RANK_MATH_VERSION') || is_file(WP_PLUGIN_DIR.'/seo-by-rank-math/rank-math.php');
        $cats = $source==='yoast' ? self::categories($after,$position,$termUpper,$first+1,$present)
            : self::metadata($source,true,$after,$position,$termUpper,$first+1,$present);
        $rows = array_merge(self::metadata($source,false,$after,$position,$upper,$first+1,$present),$cats);
        if (!$present && !$initial) throw new \RuntimeException('source_missing');
        usort($rows,static fn($a,$b)=>($a['id']<=>$b['id']) ?: ($a['slot']<=>$b['slot']));
        $items = [];
        $position = 0;
        foreach (array_slice($rows,0,$first) as $r) {
            $after = (int)$r['id'];
            $items[] = self::item($source,$r);
        }
        if (isset($rows[$first]) && (int)$rows[$first]['id']===$after) $position = (int)$rows[$first-1]['slot'];
        $done = count($items)<$first || ($after===max($upper,$termUpper) && !$position);
        return ['after'=>$after,'position'=>$position,'upper'=>$upper,'term_upper'=>$termUpper,'items'=>$items,'done'=>$done,'reason'=>$present?'':'source_missing'];
    }

    private static function item(string $source, array $r): array
    {
        $field = self::FIELDS[((int)$r['slot']-1)%4];
        $v = $r['raw_value'];
        $reason = $r['reason'] ?? '';
        if (!$reason) {
            if (!is_string($v) || strlen($v)>4096 || preg_match('//u',$v)!==1) $reason='unreadable_source';
            elseif (!preg_match('/\S/u',$v)) $reason='empty_field';
            elseif ($field==='noindex' && $source==='rank-math') {
                $robots=@unserialize($v,['allowed_classes'=>false,'max_depth'=>2]);
                $reason=is_array($robots) && array_is_list($robots) && count(array_filter($robots,'is_string'))===count($robots)
                    ? (in_array('noindex',$robots,true)?'noindex':'unsupported') : 'unreadable_source';
            } elseif ($field==='noindex') $reason=$v===($r['kind']==='product_cat'?'noindex':'1')?'noindex':'unsupported';
            elseif ($field==='canonical') $reason='canonical';
            elseif (is_serialized($v)) $reason='unreadable_source';
            elseif (preg_match(self::VARIABLE,$v)) {
                $v=self::resolve($source,$v,$r);
                if ($v===null) $reason='template';
            }
        }
        $item = ['key'=>$r['kind'].':'.$r['id'],'field'=>$field,'reason'=>$reason];
        if ($reason==='') $item['text']=$v;
        $item['version']=hash('sha256',json_encode($item,JSON_THROW_ON_ERROR));
        return $item;
    }

    private static function resolve(string $source, string $value, array $row): ?string
    {
        // Never pass an arbitrary custom-field expression to plugin code.
        $yoast=$source==='yoast';
        $allowed=$yoast ? '/%%(?:title|term_title|sep|sitename)%%/' : '/%(?:title|term|sep|sitename)%/';
        if (str_contains(preg_replace($allowed,'',$value),'%')) return null;
        if ($yoast ? !defined('WPSEO_VERSION') || !function_exists('wpseo_replace_vars')
            : !defined('RANK_MATH_VERSION') || !function_exists('rank_math') || !is_callable(['RankMath\\Helper','replace_vars'])) return null;
        $context=$row['kind']==='product_cat'?get_term((int)$row['id'],'product_cat'):get_post((int)$row['id']);
        if (!$context || is_wp_error($context)) return null;
        try {
            if ($yoast) {
                $keep=static fn()=>false;
                add_filter('wpseo_replacements_final',$keep,PHP_INT_MAX);
                try { $v=wpseo_replace_vars($value,$context); }
                finally { remove_filter('wpseo_replacements_final',$keep,PHP_INT_MAX); }
            } else {
                $vars=rank_math()->variables;
                if (!is_callable([$vars,'setup'])) return null;
                $vars->setup();
                $previous=$vars->remove_non_replaced;
                $vars->remove_non_replaced=false;
                // Rank Math caches some replacements by template text, not object.
                $prefix='merqa-'.$row['kind'].'-'.$row['id'].' ';
                try { $v=\RankMath\Helper::replace_vars($prefix.$value,$context); }
                finally { $vars->remove_non_replaced=$previous; }
                if (!is_string($v) || !str_starts_with($v,$prefix)) return null;
                $v=substr($v,strlen($prefix));
            }
        } catch (\Throwable $e) { return null; }
        return is_string($v) && strlen($v)<=4096 && preg_match('/\S/u',$v)===1 && !preg_match(self::VARIABLE,$v) ? $v : null;
    }
}

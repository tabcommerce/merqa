<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

final class RankMathRedirects
{
    public static function page(int $after, int $position, ?int $upper, int $first): array
    {
        global $wpdb;
        $table = $wpdb->prefix . 'rank_math_redirections';
        $out = ['after'=>$after,'position'=>0,'upper'=>$upper ?? 0,'items'=>[],'done'=>true,'reason'=>''];
        $found = $wpdb->get_var($wpdb->prepare('SHOW TABLES LIKE %s', $wpdb->esc_like($table)));
        if ($wpdb->last_error !== '') throw new \RuntimeException('source_unavailable');
        if ($found !== $table) {
            if ($upper !== null) throw new \RuntimeException('source_missing');
            $out['reason'] = 'source_missing';
            return $out;
        }
        if ($upper === null) {
            $out['upper'] = (int)$wpdb->get_var("SELECT MAX(id) FROM `$table`");
            if ($wpdb->last_error !== '') throw new \RuntimeException('source_unavailable');
        }
        // The resumed row may have shrunk since the previous page. Read one extra
        // row so this does not shorten the page and falsely indicate completion.
        $op = $position ? '>=' : '>';
        $rows = $wpdb->get_results($wpdb->prepare("SELECT id,status,header_code,
            CASE WHEN OCTET_LENGTH(sources)<=65536 THEN sources END AS patterns,
            CASE WHEN OCTET_LENGTH(url_to)<=2048 THEN url_to END AS dst
            FROM `$table` WHERE id $op %d AND id<=%d ORDER BY id LIMIT %d",$after,$out['upper'],$first+1),ARRAY_A);
        if ($wpdb->last_error !== '' || !is_array($rows)) throw new \RuntimeException('source_unavailable');
        foreach ($rows as $row) {
            $id = (int)$row['id'];
            $patterns = @unserialize((string)$row['patterns'], ['allowed_classes'=>false,'max_depth'=>12]);
            $patterns = is_array($patterns) && $patterns ? array_values($patterns) : [null];
            for ($i = $id === $after ? $position : 0, $n = count($patterns); $i < $n; $i++) {
                $p = $patterns[$i];
                $from = is_array($p) ? ($p['pattern'] ?? null) : null;
                $to = $row['dst'];
                $code = (int)$row['header_code'];
                $reason = '';
                if (!is_string($from) || strlen($from)>2048 || !is_string($to) || preg_match('//u',$from.$to)!==1) $reason='unreadable_source';
                elseif ($row['status']!=='active') $reason='disabled';
                elseif (($p['comparison'] ?? '')==='regex') $reason='regex';
                elseif (($p['comparison'] ?? '')!=='exact' || !empty($p['ignore'])) $reason='match';
                elseif (!in_array($code,[301,302,303,307,308],true)) $reason='non_redirect';
                elseif ($from!=='' && !str_starts_with($from,'/') && !str_contains($from,':')) {
                    if (strlen($from)>=2048) $reason='unreadable_source'; else $from='/'.$from;
                }
                $item = ['key'=>$id.':'.($i+1),'field'=>'redirect','reason'=>$reason];
                if ($reason==='') $item['value'] = ['from'=>$from,'to'=>$to,'code'=>$code];
                $item['version'] = hash('sha256',json_encode($item,JSON_THROW_ON_ERROR));
                $out['items'][] = $item;
                $out['after'] = $id;
                $out['position'] = $i+1 < $n ? $i+1 : 0;
                if (count($out['items']) === $first) {
                    $out['done'] = $id === $out['upper'] && $out['position'] === 0;
                    return $out;
                }
            }
        }
        return $out;
    }
}

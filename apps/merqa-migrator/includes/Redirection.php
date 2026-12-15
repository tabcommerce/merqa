<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

final class Redirection
{
    public static function page(int $after, ?int $upper, int $first): array
    {
        global $wpdb;
        $table = $wpdb->prefix . 'redirection_items';
        $groups = $wpdb->prefix . 'redirection_groups';
        $result = ['upper'=>$upper ?? 0, 'after'=>$after, 'done'=>true, 'items'=>[], 'reason'=>''];
        foreach ([$table,$groups] as $name) {
            $found = $wpdb->get_var($wpdb->prepare('SHOW TABLES LIKE %s', $wpdb->esc_like($name)));
            if ($wpdb->last_error !== '') throw new \RuntimeException('source_unavailable');
            if ($found !== $name) {
                if ($upper !== null || $name === $groups) throw new \RuntimeException('source_missing');
                $result['reason'] = 'source_missing';
                return $result;
            }
        }
        if ($upper === null) {
            $result['upper'] = (int)$wpdb->get_var("SELECT MAX(id) FROM `$table`");
            if ($wpdb->last_error !== '') throw new \RuntimeException('source_unavailable');
        }
        // Conditional projections bound PHP memory even for malformed vendor TEXT cells.
        $rows = $wpdb->get_results($wpdb->prepare("SELECT r.id,r.status,g.status AS group_status,r.regex,r.match_type,r.action_type,r.action_code,
            CASE WHEN r.match_data IS NULL THEN '' WHEN OCTET_LENGTH(r.match_data)<=8192 THEN r.match_data END AS flags,
            CASE WHEN OCTET_LENGTH(r.url)<=2048 THEN r.url END AS src,
            CASE WHEN OCTET_LENGTH(r.action_data)<=2048 THEN r.action_data END AS dst
            FROM `$table` r LEFT JOIN `$groups` g ON g.id=r.group_id WHERE r.id>%d AND r.id<=%d ORDER BY r.id LIMIT %d",
            $after,$result['upper'],$first), ARRAY_A);
        if ($wpdb->last_error !== '' || !is_array($rows)) throw new \RuntimeException('source_unavailable');
        $settings = $wpdb->get_results("SELECT CASE WHEN OCTET_LENGTH(option_value)<=65536 THEN option_value END AS raw_settings
            FROM `$wpdb->options` WHERE option_name='redirection_options'", ARRAY_A);
        if ($wpdb->last_error !== '' || !is_array($settings)) throw new \RuntimeException('source_unavailable');
        $options = false;
        if ($settings) {
            $options = @unserialize((string)$settings[0]['raw_settings'], ['allowed_classes'=>false,'max_depth'=>16]);
            if (!is_array($options)) throw new \RuntimeException('unreadable_source');
        }
        foreach ($rows as $r) {
            $id = (string)$r['id'];
            $result['after'] = (int)$id;
            $flags = $r['flags'] === '' ? [] : json_decode((string)$r['flags'], true, 16);
            $source = $flags['source'] ?? [];
            $code = (int)$r['action_code'];
            $reason = '';
            if (!is_array($flags) || !is_array($source) || !is_string($r['src']) || !is_string($r['dst']) || preg_match('//u',$r['src'].$r['dst']) !== 1) $reason = 'unreadable_source';
            elseif ($r['status'] !== 'enabled' || $r['group_status'] !== 'enabled') $reason = 'disabled';
            elseif (array_diff(array_keys($flags), ['source','match','options']) || array_diff(array_keys($source), ['flag_regex','flag_case','flag_trailing','flag_query'])) $reason = 'unsupported';
            elseif (!empty($r['regex']) || !empty($source['flag_regex'])) $reason = 'regex';
            elseif ($r['match_type'] !== 'url' || !empty($flags['match']) || !empty($flags['options']) || ($source['flag_case'] ?? $options['flag_case'] ?? ($options === false)) || !in_array($source['flag_query'] ?? $options['flag_query'] ?? 'exact',['exact','exactorder','ignore'],true)) $reason = 'match';
            elseif ($r['action_type'] !== 'url' || !in_array($code,[301,302,303,307,308],true)) $reason = 'non_redirect';
            $item = ['key'=>$id, 'field'=>'redirect', 'reason'=>$reason];
            if ($reason === '') $item['value'] = ['from'=>$r['src'], 'to'=>$r['dst'], 'code'=>$code];
            $item['version'] = hash('sha256', json_encode($item, JSON_THROW_ON_ERROR));
            $result['items'][] = $item;
        }
        $result['done'] = count($rows) < $first || $result['after'] >= $result['upper'];
        return $result;
    }
}

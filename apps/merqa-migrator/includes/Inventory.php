<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

/** Pages a small, fully read inventory by one-based ordinal. Every version binds the whole inventory. */
final class Inventory
{
    /** @param list<array> $entries items without key or version, in a deterministic order */
    public static function page(array $entries, int $cap, int $after, ?int $upper, int $first): array
    {
        // Never select a destination from part of an oversized inventory.
        if (count($entries) > $cap) throw new \RuntimeException('unreadable_source');
        // Ordinals are only stable while the inventory is. Changed content also changes every version.
        if ($upper !== null && $upper !== count($entries)) throw new \RuntimeException('source_changed');
        $whole = hash('sha256', json_encode($entries, JSON_THROW_ON_ERROR));
        $result = ['after'=>$after,'upper'=>count($entries),'items'=>[],'done'=>true,'reason'=>''];
        foreach (array_slice($entries, $after, $first) as $entry) {
            $item = ['key'=>(string)++$result['after']] + $entry;
            $item['version'] = hash('sha256', json_encode($item, JSON_THROW_ON_ERROR)."\n".$whole);
            $result['items'][] = $item;
        }
        $result['done'] = count($result['items']) < $first || $result['after'] === $result['upper'];
        return $result;
    }

    /** @return array<string, mixed> decoded options; an oversized or corrupt document refuses the page */
    public static function options(string $table, string $where): array
    {
        global $wpdb;
        $rows = $wpdb->get_results("SELECT option_name,CASE WHEN OCTET_LENGTH(option_value)<=1048576 THEN option_value END AS val
            FROM `$table` WHERE $where ORDER BY option_name LIMIT 200", ARRAY_A);
        if ($wpdb->last_error !== '' || !is_array($rows)) throw new \RuntimeException('source_unavailable');
        $out = [];
        foreach ($rows as $row) {
            $raw = $row['val'];
            if ($raw === null) throw new \RuntimeException('unreadable_source');
            $value = $raw;
            if (preg_match('/^(?:[aOCs]:\d+:|[bid]:[^;]*;$|N;$)/', $raw)) {
                $value = @unserialize($raw, ['allowed_classes'=>false,'max_depth'=>32]);
                if ($value === false && $raw !== 'b:0;') throw new \RuntimeException('unreadable_source');
            }
            $out[$row['option_name']] = $value;
        }
        return $out;
    }

    public static function quoted(array $values): string
    {
        global $wpdb;
        return implode(',', array_map(static fn($v) => $wpdb->prepare('%s', $v), $values));
    }

    /** A plugin counts as active when an active plugin file lives in its directory. */
    public static function active(string $slug): bool
    {
        $plugins = (array)get_option('active_plugins', []);
        if (is_multisite()) $plugins = array_merge($plugins, array_keys((array)get_site_option('active_sitewide_plugins', [])));
        foreach ($plugins as $file) if (is_string($file) && str_starts_with($file, $slug.'/')) return true;
        return false;
    }
}

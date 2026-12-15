<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

/**
 * The product ID rule each earlier Google or Meta feed plugin was configured with. Reads exact plugin
 * storage keys only: no product data, no feed names, no advertising account, no vendor code.
 */
final class FeedIds
{
    // One signed page holds the whole inventory, so an apply is atomic.
    public const CAP = 50;
    private const PFP_GOOGLE = 'd4cb75caae5a73ac6b01171816b33bfb';
    // AdTribes 13.5.9 includes/I18n/legacy_channel_statics.php:86.
    private const PFP_META = 'a80023c048bcf50aa70821992617d970';
    private const AFFIX = '/^[A-Za-z0-9_.:\/-]{0,32}$/D';
    private const KEY = '/^[A-Za-z0-9_-]{1,64}$/D';

    /** A rule in canonical form, or null when it is not one Merqa can reproduce. */
    private static function rule(?array $in): ?array
    {
        if ($in === null) return null;
        $rule = ['base'=>$in['base'],'prefix'=>$in['prefix'] ?? '','suffix'=>$in['suffix'] ?? '','key'=>$in['key'] ?? '','inherit'=>$in['inherit'] ?? false];
        if (!preg_match(self::AFFIX, $rule['prefix']) || !preg_match(self::AFFIX, $rule['suffix'])) return null;
        if ($rule['base'] === 'meta' && !preg_match(self::KEY, $rule['key'])) return null;
        return $rule + (isset($in['fallback_prefix']) ? ['fallback_prefix'=>$in['fallback_prefix']] : []);
    }

    private static function feed(string $plugin, string $destination, ?array $rule, string $variations, string $language = '', bool $enabled = true): array
    {
        $rule = self::rule($rule);
        return ['field'=>$destination,'reason'=>$rule === null ? 'unsupported' : 'target_unverified', 'feed'=>['plugin'=>$plugin,
            'active'=>$enabled && Inventory::active($plugin),'rule'=>$rule,'variations'=>$variations,'language'=>preg_match('/^[A-Za-z_-]{1,20}$/D', $language) ? $language : '']];
    }

    private static function version(string $slug): string
    {
        if (!function_exists('get_plugins')) require_once ABSPATH.'wp-admin/includes/plugin.php';
        foreach (get_plugins() as $file => $plugin) if (str_starts_with($file, $slug.'/')) return (string)($plugin['Version'] ?? '');
        return '';
    }

    public static function page(int $after, ?int $upper, int $first): array
    {
        global $wpdb;
        $rows = static function (string $sql) use ($wpdb): array {
            $rows = $wpdb->get_results($sql, ARRAY_A);
            if ($wpdb->last_error !== '' || !is_array($rows)) throw new \RuntimeException('source_unavailable');
            return $rows;
        };
        $names = ['gla_merchant_id','woocommerce_gpf_config','adt_cron_projects','cron_projects','wc_facebook_product_catalog_id'];
        $options = Inventory::options($wpdb->options, 'option_name IN ('.Inventory::quoted($names).')');
        $feeds = [];
        if (!empty($options['gla_merchant_id']) || $rows("SELECT 1 FROM $wpdb->postmeta WHERE meta_key='_wc_gla_google_ids' LIMIT 1")) {
            $feeds[] = self::feed('google-listings-and-ads', 'google', ['base'=>'id','prefix'=>'gla_'], 'each');
        }
        if (is_array($options['woocommerce_gpf_config'] ?? null)) {
            $known = in_array(self::version('woocommerce-product-feeds'), ['9.0.1','10.10.5'], true);
            $feeds[] = self::feed('woocommerce-product-feeds', 'google', $known ? ['base'=>'id','prefix'=>'woocommerce_gpf_'] : null,
                ($options['woocommerce_gpf_config']['include_variations'] ?? '') === 'on' ? 'each' : 'parent');
        }
        // Free 1.1.0 exposes one built-in Google XML feed whenever the plugin is active.
        $yith = 'yith-google-product-feed-for-woocommerce';
        if (Inventory::active($yith)) {
            $original = self::version($yith) === '1.1.0' && !has_filter('yith_wcgpf_google_default_rows')
                && !has_filter('yith_wcgpf_get_products_mapping') && !has_filter('yith_wcgpf_get_content_xml');
            $feeds[] = self::feed($yith, 'google', $original ? ['base'=>'id'] : null, 'none');
        }
        if (is_string($options['wc_facebook_product_catalog_id'] ?? null) && $options['wc_facebook_product_catalog_id'] !== '') {
            // Distributed includes/fbutils.php:181 (3.5.0), :242 (3.7.9).
            $rule = has_filter('wc_facebook_fb_retailer_id') ? null : match (self::version('facebook-for-woocommerce')) {
                '3.5.0' => ['base'=>'sku_and_id','fallback_prefix'=>'wc_post_id_'],
                '3.7.9' => ['base'=>'id'],
                default => null,
            };
            $feeds[] = self::feed('facebook-for-woocommerce', 'meta', $rule, 'each');
        }
        $pfp = self::product_feed_pro($rows);
        if (!$pfp) {
            $legacy = $options['adt_cron_projects'] ?? $options['cron_projects'] ?? null;
            foreach (is_array($legacy) ? $legacy : [] as $project) {
                if (!is_array($project) || !in_array($project['channel_hash'] ?? '', [self::PFP_GOOGLE,self::PFP_META], true)) continue;
                $pfp[] = self::feed('woo-product-feed-pro', $project['channel_hash'] === self::PFP_META ? 'meta' : 'google', self::pfp_rule($project['attributes'] ?? null, false),
                    ($project['product_variations'] ?? '') === 'on' ? 'each' : 'none', '', ($project['active'] ?? '') === 'true');
            }
        }
        array_push($feeds, ...$pfp);
        $ctx = Inventory::options($wpdb->options, $wpdb->prepare('option_name LIKE %s OR option_name LIKE %s', $wpdb->esc_like('wf_feed_').'%', $wpdb->esc_like('wf_config').'%'));
        $seen = [];
        foreach ($ctx as $name => $value) {
            $slug = str_starts_with($name, 'wf_feed_') ? substr($name, 8) : substr($name, 9);
            $rules = is_array($value) && is_array($value['feedrules'] ?? null) ? $value['feedrules'] : $value;
            if (!is_array($rules) || !in_array($rules['provider'] ?? '', ['google','facebook'], true) || isset($seen[$slug])) continue;
            $seen[$slug] = true;
            $mode = (string)($rules['is_variations'] ?? 'y');
            $feeds[] = self::feed('webappick-product-feed-for-woocommerce', $rules['provider'] === 'facebook' ? 'meta' : 'google', self::ctx_rule($rules),
                in_array($mode, ['','y','both'], true) ? 'each' : ($mode === 'n' ? 'parent' : 'one'), is_string($rules['feedLanguage'] ?? null) ? $rules['feedLanguage'] : '');
        }
        return Inventory::page($feeds, self::CAP, $after, $upper, $first);
    }

    private static function product_feed_pro(callable $rows): array
    {
        global $wpdb;
        $keys = Inventory::quoted(['adt_channel_hash','adt_feed_attributes','adt_attributes','adt_data_version','adt_include_product_variations']);
        $posts = [];
        foreach ($rows("SELECT p.ID AS id,p.post_status AS status,m.meta_key AS k,CASE WHEN OCTET_LENGTH(m.meta_value)<=1048576 THEN m.meta_value END AS val
            FROM $wpdb->posts p JOIN $wpdb->postmeta m ON m.post_id=p.ID AND m.meta_key IN ($keys)
            WHERE p.post_type='adt_product_feed' AND p.post_status IN ('publish','draft') ORDER BY p.ID,m.meta_id LIMIT 1000") as $row) {
            if ($row['val'] === null) throw new \RuntimeException('unreadable_source');
            $value = $row['val'];
            if (preg_match('/^a:\d+:/', $value)) {
                $value = @unserialize($value, ['allowed_classes'=>false,'max_depth'=>32]);
                if ($value === false) throw new \RuntimeException('unreadable_source');
            }
            $posts[$row['id']] ??= ['status'=>$row['status'],'meta'=>[]];
            $posts[$row['id']]['meta'][$row['k']] = $value;
        }
        $feeds = [];
        foreach ($posts as $post) {
            $meta = $post['meta'];
            if (!in_array($meta['adt_channel_hash'] ?? '', [self::PFP_GOOGLE,self::PFP_META], true)) continue;
            $modern = is_array($meta['adt_data_version'] ?? null) && !empty($meta['adt_data_version']['feed_attributes']);
            $feeds[] = self::feed('woo-product-feed-pro', $meta['adt_channel_hash'] === self::PFP_META ? 'meta' : 'google',
                self::pfp_rule($modern ? ($meta['adt_feed_attributes'] ?? null) : ($meta['adt_attributes'] ?? null), $modern),
                ($meta['adt_include_product_variations'] ?? '') === 'yes' ? 'each' : 'none', '', $post['status'] === 'publish');
        }
        return $feeds;
    }

    /** Product Feed PRO's g:id row: field id, sku, sku_id or custom_attributes_{key}, with prefix and suffix. */
    private static function pfp_rule($rows, bool $modern): ?array
    {
        foreach (is_array($rows) ? $rows : [] as $row) {
            if (!is_array($row) || ($row[$modern ? 'feed_name' : 'attribute'] ?? '') !== 'g:id') continue;
            if ($modern ? ($row['source'] ?? '') !== 'field' : ($row['static_value'] ?? '') === 'true') return null;
            $field = (string)($row[$modern ? 'source_value' : 'mapfrom'] ?? '');
            $affix = ['prefix'=>(string)($row['prefix'] ?? ''),'suffix'=>(string)($row['suffix'] ?? '')];
            if (str_starts_with($field, 'custom_attributes_')) return ['base'=>'meta','key'=>substr($field, 18)] + $affix;
            $base = ['id'=>'id','sku'=>'sku','sku_id'=>'sku_and_id'][$field] ?? null;
            return $base === null ? null : ['base'=>$base] + $affix;
        }
        return ['base'=>'id'];
    }

    /** CTX Feed's id row: attribute id, sku, sku_id or wf_cattr_{key}, with prefix and suffix. */
    private static function ctx_rule(array $rules): ?array
    {
        $index = array_search('id', is_array($rules['mattributes'] ?? null) ? $rules['mattributes'] : [], true);
        if ($index === false) return ['base'=>'id'];
        if ((($rules['type'] ?? [])[$index] ?? 'attribute') !== 'attribute') return null;
        $field = (string)(($rules['attributes'] ?? [])[$index] ?? '');
        $affix = ['prefix'=>(string)(($rules['prefix'] ?? [])[$index] ?? ''),'suffix'=>(string)(($rules['suffix'] ?? [])[$index] ?? '')];
        if (str_starts_with($field, 'wf_cattr_')) return ['base'=>'meta','key'=>substr($field, 9),'inherit'=>true] + $affix;
        $base = ['id'=>'id','sku'=>'sku','sku_id'=>'sku_or_id'][$field] ?? null;
        return $base === null ? null : ['base'=>$base] + $affix;
    }
}

<?php
namespace Merqa\Migrator;

defined('ABSPATH') || exit;

/** Public tracking identities in explicitly supported plugin settings. Never loads vendor code or fetches a page. */
final class Tracking
{
    // One signed page holds the whole inventory, so an apply is atomic.
    public const CAP = 50;
    // Witness name => plugin directory.
    private const PLUGINS = [
        'yoast'=>'wordpress-seo', 'rank-math'=>'seo-by-rank-math', 'seopress'=>'wp-seopress', 'aioseo'=>'all-in-one-seo-pack',
        'gtm4wp'=>'duracelltomi-google-tag-manager', 'site-kit'=>'google-site-kit', 'woo-analytics'=>'woocommerce-google-analytics-integration',
        'google-woo'=>'google-listings-and-ads', 'facebook-woo'=>'facebook-for-woocommerce', 'meta-pixel'=>'official-facebook-pixel',
        'pixelyoursite'=>'pixelyoursite', 'pinterest-woo'=>'pinterest-for-woocommerce', 'tiktok'=>'tiktok-for-business',
    ];
    // An empty field selects the scalar option. All other fields are exact keys, never recursive searches.
    private const OPTIONS = [
        'wpseo' => ['yoast', ['googleverify'=>'site_verification_google','msverify'=>'site_verification_microsoft']],
        'wpseo_social' => ['yoast', ['pinterestverify'=>'site_verification_pinterest']],
        'rank-math-options-general' => ['rank-math', ['google_verify'=>'site_verification_google','bing_verify'=>'site_verification_microsoft','pinterest_verify'=>'site_verification_pinterest']],
        'seopress_advanced_option_name' => ['seopress', [
            'seopress_advanced_advanced_google'=>'site_verification_google','seopress_advanced_advanced_bing'=>'site_verification_microsoft',
            'seopress_advanced_advanced_pinterest'=>'site_verification_pinterest','seopress_advanced_advanced_facebook'=>'site_verification_meta',
        ]],
        'aioseo_options' => ['aioseo', ['google'=>'site_verification_google','bing'=>'site_verification_microsoft','pinterest'=>'site_verification_pinterest']],
        'pinterest_for_woocommerce_data' => ['pinterest-woo', ['verification_code'=>'site_verification_pinterest']],
        'gtm4wp-options' => ['gtm4wp', ['gtm-code'=>'gtm_csv', 'gtm-containers'=>'gtm_rows']],
        'googlesitekit_tagmanager_settings' => ['site-kit', ['containerID'=>'gtm','containerId'=>'gtm','container_id'=>'gtm','ampContainerID'=>'amp_container']],
        'googlesitekit_analytics-4_settings' => ['site-kit', ['measurementID'=>'direct','googleTagID'=>'direct']],
        'googlesitekit_ads_settings' => ['site-kit', ['conversionID'=>'google_ads']],
        'woocommerce_google_analytics_settings' => ['woo-analytics', ['ga_id'=>'direct']],
        'woocommerce_ga_id' => ['woo-analytics', [''=>'direct']],
        'gla_ads_conversion_action' => ['google-woo', ['conversion_id'=>'google_ads']],
        'wc_facebook_pixel_id' => ['facebook-woo', [''=>'meta_pixel']],
        'wc_facebook_merchant_access_token' => ['facebook-woo', [''=>'server_token']],
        'wc_facebook_page_access_token' => ['facebook-woo', [''=>'server_token']],
        'wc_facebook_access_token' => ['facebook-woo', [''=>'server_token']],
        'woocommerce_facebookcommerce_settings' => ['facebook-woo', ['wc_facebook_pixel_id'=>'meta_pixel','access_token'=>'server_token']],
        'facebook_config' => ['shared-facebook', ['pixel_id'=>'meta_pixel','access_token'=>'server_token']],
        'facebook_business_extension_config' => ['meta-pixel', ['facebook_pixel_id'=>'meta_pixel','facebook_access_token'=>'server_token']],
        'facebook_fbl4b_config' => ['meta-pixel', ['fbl4b_pixel_id'=>'meta_pixel','fbl4b_access_token'=>'server_token']],
        'pys_facebook' => ['pixelyoursite', ['pixel_id'=>'meta_pixel','server_access_api_token'=>'server_token']],
        'pys_gtm' => ['pixelyoursite', ['gtm_id'=>'gtm']],
        'pys_ga' => ['pixelyoursite', ['tracking_id'=>'direct']],
        'pys_bing' => ['pixelyoursite', ['pixel_id'=>'other_pixel']],
        'pys_openai' => ['pixelyoursite', ['pixel_id'=>'other_pixel','server_access_api_token'=>'server_token']],
        'pys_pinterest' => ['pixelyoursite', ['pixel_id'=>'pinterest','server_access_api_token'=>'server_token']],
        'pinterest_for_woocommerce' => ['pinterest-woo', ['tracking_tag'=>'pinterest']],
        'tt4b_pixel_code' => ['tiktok', [''=>'tiktok']],
        'tt4b_access_token' => ['tiktok', [''=>'server_token']],
    ];
    private const REDACTED = [
        'ga4'=>'direct_tag', 'google_ads'=>'direct_tag', 'google_tag'=>'direct_tag', 'tiktok'=>'unsupported_pixel', 'pinterest'=>'unsupported_pixel',
        'other_pixel'=>'unsupported_pixel', 'amp_container'=>'unsupported_container', 'invalid_id'=>'invalid_id', 'server_token'=>'server_token',
    ];

    public static function page(int $after, ?int $upper, int $first): array
    {
        global $wpdb;
        $names = array_keys(self::OPTIONS);
        $options = Inventory::options($wpdb->options, 'option_name IN ('.Inventory::quoted($names).')');
        $table = $wpdb->prefix.'pys_options';
        $found = $wpdb->get_var($wpdb->prepare('SHOW TABLES LIKE %s', $wpdb->esc_like($table)));
        if ($wpdb->last_error !== '') throw new \RuntimeException('source_unavailable');
        if ($found === $table) {
            $pys = array_values(array_filter($names, static fn($name) => str_starts_with($name, 'pys_')));
            $options = Inventory::options($table, 'option_name IN ('.Inventory::quoted($pys).')') + $options;
        }
        // These two option documents nest the public fields alongside private settings.
        if (isset($options['aioseo_options'])) {
            $aio = $options['aioseo_options'];
            if (is_string($aio)) $aio = json_decode($aio, true, 32);
            $options['aioseo_options'] = is_array($aio) ? ($aio['webmasterTools'] ?? []) : [];
        }
        $pinterest = $options['pinterest_for_woocommerce_data'] ?? null;
        if (is_array($pinterest)) $options['pinterest_for_woocommerce_data'] = $pinterest['verification_data'] ?? [];
        $findings = [];
        foreach (self::OPTIONS as $key => [$plugin, $fields]) {
            if (!isset($options[$key])) continue;
            $witnesses = [];
            foreach ($plugin === 'shared-facebook' ? ['facebook-woo','meta-pixel'] : [$plugin] as $name) {
                $witnesses[$plugin.':'.$name] = ($plugin === 'shared-facebook' ? ['shared'=>true] : []) + ['plugin'=>$name,'active'=>Inventory::active(self::PLUGINS[$name])];
            }
            foreach ($fields as $field => $kind) {
                $value = $field === '' ? $options[$key] : (is_array($options[$key]) ? ($options[$key][$field] ?? null) : null);
                if ($kind === 'gtm_csv' && is_string($value)) $value = explode(',', $value);
                if ($kind === 'gtm_rows' && is_array($value)) $value = array_column($value, 'id');
                if ($kind === 'gtm_csv' || $kind === 'gtm_rows') $kind = 'gtm';
                if (str_starts_with($kind, 'site_verification_') && is_array($value)) continue;
                foreach (is_array($value) ? $value : [$value] as $entry) {
                    if ($entry === null || $entry === '' || $entry === false) continue;
                    self::record($findings, $kind, $entry, $witnesses);
                }
            }
        }
        foreach ($findings as &$finding) $finding['sources'] = array_values($finding['sources']);
        return Inventory::page(array_values($findings), self::CAP, $after, $upper, $first);
    }

    private static function record(array &$findings, string $kind, mixed $entry, array $witnesses): void
    {
        $value = is_string($entry) || is_int($entry) ? trim((string)$entry) : '';
        $id = '';
        if (str_starts_with($kind, 'site_verification_')) {
            if (strlen($value) <= 256 && preg_match('~^[A-Za-z0-9_./:+-]+={0,2}$~D', $value) && !preg_match('~^(javascript|data|vbscript):~i', $value)) $id = $value;
            else $kind = 'invalid_id';
        } elseif ($kind === 'gtm' && preg_match('/^GTM-[A-Z0-9]{4,20}$/D', strtoupper($value))) {
            $id = strtoupper($value);
        } elseif ($kind === 'meta_pixel' && preg_match('/^[1-9][0-9]{0,24}$/D', $value)) {
            $id = $value;
        } elseif ($kind === 'gtm' || $kind === 'meta_pixel') {
            $kind = 'invalid_id';
        } elseif ($kind === 'direct') {
            $kind = str_starts_with($value, 'G-') ? 'ga4' : (str_starts_with($value, 'AW-') ? 'google_ads' : 'google_tag');
        }
        // Tokens and unsupported values are presence-only, including in keys and error paths.
        $key = $id === '' ? count($findings) : "$kind:$id";
        if (!isset($findings[$key])) {
            // Stop before a hostile settings list grows the inventory in memory.
            if (count($findings) >= self::CAP) throw new \RuntimeException('unreadable_source');
            $findings[$key] = ['field'=>$kind,'reason'=>self::REDACTED[$kind] ?? ''];
            if ($id !== '') $findings[$key]['text'] = $id;
        }
        $findings[$key]['sources'] = ($findings[$key]['sources'] ?? []) + $witnesses;
    }
}

<?php
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH',__DIR__);
define('ARRAY_A','ARRAY_A');
function add_action(...$args) {}
function get_plugins() { global $plugins; return $plugins; }
function get_option($name,$default=false) { global $active; return $name==='active_plugins' ? $active : $default; }
function is_multisite() { return false; }
function has_filter($hook) { global $filters; return in_array($hook,$filters,true); }
class WP_Error { public function __construct(public $code, public $message, public $data) {} }
class WP_REST_Response { public function __construct(public $data, public $status, public $headers) {} }
class WP_REST_Request {
    public function __construct(public $body) {}
    public function get_json_params() { return $this->body; }
    public function get_query_params() { return []; }
}
require __DIR__.'/SourceFixture.php';
require dirname(__DIR__).'/merqa-migrator.php';
$db=tempnam(sys_get_temp_dir(),'merqa-inventories');
try {
    $wpdb=new SourceFixture($db);
    $sql=static fn($q)=>$wpdb->get_results($q,ARRAY_A);
    $option=static fn($name,$value)=>$sql($wpdb->prepare('INSERT OR REPLACE INTO shop_x_options VALUES (%s,%s)',$name,is_string($value)?$value:serialize($value)));
    $req=['source_id'=>'77777777-7777-4777-8777-777777777777','run'=>'88888888-8888-4888-8888-888888888888',
        'module'=>'tracking-ids','source'=>'plugins','scopes'=>['imports.read','imports.write'],'upper'=>null,'after'=>0,'first'=>50];
    $call=static fn($extra=[])=>\Merqa\Migrator\page(new WP_REST_Request($extra+$req));
    $page=static function ($extra=[]) use ($call) {
        $res=$call($extra);
        check($res instanceof WP_REST_Response,'inventory page refused: '.($res->code??''));
        return $res->data['page'];
    };
    $sql('CREATE TABLE shop_x_options(option_name text PRIMARY KEY,option_value text)');
    $sql('CREATE TABLE shop_x_posts(ID integer PRIMARY KEY,post_type text,post_status text)');
    $sql('CREATE TABLE shop_x_postmeta(meta_id integer PRIMARY KEY,post_id int,meta_key text,meta_value text)');
    $plugins=$filters=[]; $active=['duracelltomi-google-tag-manager/duracelltomi-google-tag-manager-for-wordpress.php'];
    $empty=$page();
    check($empty['done'] && $empty['upper']===0 && $empty['items']===[] && $empty['reason']==='','an empty inventory is a result, not a missing source');

    $option('gtm4wp-options',['gtm-code'=>'gtm-abcd, GTM-ABCD','private'=>'PRIVATE']);
    $option('pys_gtm',['gtm_id'=>'GTM-ABCD']);
    $option('facebook_config',['pixel_id'=>'123456','access_token'=>'SECRET-TOKEN']);
    $option('woocommerce_ga_id','G-PRIVATE1');
    $option('wpseo',['googleverify'=>'abc_DEF-1','msverify'=>'<script>']);
    $option('unrelated_option','GTM-ZZZZ');
    $t=$page();
    $got=array_map(static fn($i)=>[$i['key'],$i['field'],$i['reason'],$i['text']??null,array_column($i['sources'],'plugin')],$t['items']);
    check($got===[['1','site_verification_google','','abc_DEF-1',['yoast']],['2','invalid_id','invalid_id',null,['yoast']],['3','gtm','','GTM-ABCD',['gtm4wp','pixelyoursite']],
        ['4','ga4','direct_tag',null,['woo-analytics']],['5','meta_pixel','','123456',['facebook-woo','meta-pixel']],['6','server_token','server_token',null,['facebook-woo','meta-pixel']]],'public IDs merge; other settings are presence only');
    check($t['done'] && $t['upper']===6 && $t['items'][2]['sources'][0]==['plugin'=>'gtm4wp','active'=>true] && $t['items'][4]['sources'][0]==['shared'=>true,'plugin'=>'facebook-woo','active'=>false],'witnesses');
    foreach (['PRIVATE','SECRET','G-PRIVATE1','script','ZZZZ'] as $secret) check(!str_contains(json_encode($t),$secret),'leaked '.$secret);
    $part=$page(['upper'=>6,'after'=>4,'first'=>1]);
    check(!$part['done'] && $part['items'][0]===$t['items'][4],'ordinal resume');
    $option('pys_gtm',['gtm_id'=>'GTM-OTHER']);
    check($call(['upper'=>6,'after'=>4])->code==='source_changed','a changed inventory size refuses later ordinals');
    check($page()['items'][0]['version']!==$t['items'][0]['version'],'every version binds the whole inventory');
    $many=[]; for ($i=0;$i<60;$i++) $many[]=['id'=>'GTM-AAAA'.$i];
    $option('gtm4wp-options',['gtm-containers'=>$many]);
    check($call()->code==='unreadable_source','never page part of an oversized inventory');
    $option('gtm4wp-options','a:1:{broken');
    check($call()->code==='unreadable_source','corrupt settings refuse the inventory');
    $sql("DELETE FROM shop_x_options");
    echo "PASS tracking inventory: exact option keys, merged witnesses, redaction, ordinal pages bound to the whole inventory\n";

    $feeds=['module'=>'google-offer-ids'];
    check($page($feeds)['upper']===0,'no feed plugin storage');
    $option('gla_merchant_id','12345');
    $option('woocommerce_gpf_config',['include_variations'=>'on']);
    $option('wc_facebook_product_catalog_id','998877');
    $option('wf_feed_summer',['feedrules'=>['provider'=>'google','filename'=>'PRIVATE NAME','mattributes'=>['title','id'],'type'=>['attribute','attribute'],
        'attributes'=>['title','wf_cattr_gtin'],'prefix'=>['','P-'],'suffix'=>['',''],'feedLanguage'=>'fr','is_variations'=>'n']]);
    $option('wf_config_meta',['provider'=>'facebook','mattributes'=>['id'],'type'=>['pattern'],'attributes'=>['x']]);
    $option('wf_feed_other',['provider'=>'pinterest']);
    $sql("INSERT INTO shop_x_posts VALUES (5,'adt_product_feed','publish'),(6,'adt_product_feed','draft'),(7,'adt_product_feed','trash')");
    $attrs=serialize([['feed_name'=>'g:id','source'=>'field','source_value'=>'sku_id','prefix'=>'x_','suffix'=>'']]);
    $sql($wpdb->prepare("INSERT INTO shop_x_postmeta(post_id,meta_key,meta_value) VALUES (5,'adt_channel_hash','d4cb75caae5a73ac6b01171816b33bfb'),(5,'adt_data_version',%s),(5,'adt_feed_attributes',%s),
        (5,'adt_include_product_variations','yes'),(6,'adt_channel_hash','a80023c048bcf50aa70821992617d970'),(6,'adt_attributes',%s),(7,'adt_channel_hash','d4cb75caae5a73ac6b01171816b33bfb')",
        serialize(['feed_attributes'=>true]),$attrs,serialize([['attribute'=>'g:id','static_value'=>'true']])));
    $plugins=['facebook-for-woocommerce/facebook-for-woocommerce.php'=>['Version'=>'3.5.0'],'woocommerce-product-feeds/woocommerce-gpf.php'=>['Version'=>'11.0.0']];
    $active=['woo-product-feed-pro/woocommerce-sea.php','google-listings-and-ads/google-listings-and-ads.php'];
    $f=$page($feeds);
    $rule=static fn($base,$extra=[])=>$extra+['base'=>$base,'prefix'=>'','suffix'=>'','key'=>'','inherit'=>false];
    $got=array_map(static fn($i)=>[$i['field'],$i['reason'],$i['feed']['plugin'],$i['feed']['active'],$i['feed']['rule'],$i['feed']['variations'],$i['feed']['language']],$f['items']);
    check($got==[['google','target_unverified','google-listings-and-ads',true,$rule('id',['prefix'=>'gla_']),'each',''],
        ['google','unsupported','woocommerce-product-feeds',false,null,'each',''],
        ['meta','target_unverified','facebook-for-woocommerce',false,$rule('sku_and_id',['fallback_prefix'=>'wc_post_id_']),'each',''],
        ['google','target_unverified','woo-product-feed-pro',true,$rule('sku_and_id',['prefix'=>'x_']),'each',''],
        ['meta','unsupported','woo-product-feed-pro',false,null,'none',''],
        ['meta','unsupported','webappick-product-feed-for-woocommerce',false,null,'each',''],
        ['google','target_unverified','webappick-product-feed-for-woocommerce',false,$rule('meta',['key'=>'gtin','inherit'=>true,'prefix'=>'P-']),'parent','fr']],'rules per configured feed');
    check($f['done'] && array_column($f['items'],'key')===['1','2','3','4','5','6','7'] && !str_contains(json_encode($f),'PRIVATE') && !str_contains(json_encode($f),'998877') && !str_contains(json_encode($f),'12345'),'no feed names or account IDs');
    $filters=['wc_facebook_fb_retailer_id'];
    check($page($feeds)['items'][2]['feed']['rule']===null,'custom retailer IDs cannot be reproduced');
    foreach ([['position'=>1,'after'=>1,'upper'=>7],['source'=>'yoast'],['upper'=>7,'after'=>8]] as $invalid) check($call($feeds+$invalid)->code==='invalid_page','refuse a wrong window');
    echo "PASS feed ID rule inventory: Google and Meta plugin rules, unsupported mappings, no product or account data\n";
} finally { unlink($db); }

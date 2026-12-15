<?php
// Exercise the page callback and its SQL without a Woo installation. The
// separate --p5-native leg covers actual WP/MySQL, signature and uninstall.
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH', __DIR__);
define('WP_PLUGIN_DIR', __DIR__);
define('ARRAY_A', 'ARRAY_A');
function add_action(...$args) {}
function is_serialized($v) { return $v==='b:0;' || @unserialize($v,['allowed_classes'=>false])!==false; }
// Simulated vendor resolvers would also expand private variables if the
// reader passed them through. The contract test must reject that input.
function get_post($id) { return (object)['ID'=>$id]; }
function is_wp_error($value) { return $value instanceof WP_Error; }
function add_filter(...$args) {}
function remove_filter(...$args) {}
function wpseo_replace_vars($template,$ctx) { return str_replace(['%%title%%','%%cf_private%%'],['Post '.$ctx->ID,'out of scope'],$template); }
class FixtureRankVars { public $remove_non_replaced=true; public function setup() {} }
function rank_math() { static $plugin; return $plugin ??= (object)['variables'=>new FixtureRankVars()]; }
class FixtureRankHelper {
    public static function replace_vars($template,$ctx) { return str_replace(['%title%','%customfield(private)%'],['Post '.$ctx->ID,'out of scope'],$template); }
}
class_alias(FixtureRankHelper::class,'RankMath\\Helper');
class WP_Error { public function __construct(public $code, public $message, public $data) {} }
class WP_REST_Response { public function __construct(public $data, public $status, public $headers) {} }
class WP_REST_Request {
    public function __construct(public $body) {}
    public function get_json_params() { return $this->body; }
    public function get_query_params() { return []; }
}
require __DIR__.'/SourceFixture.php';
require dirname(__DIR__).'/merqa-migrator.php';
$db=tempnam(sys_get_temp_dir(),'merqa-seo');
try {
    $wpdb=new SourceFixture($db);
    $sql=static fn($q)=>$wpdb->get_results($q,ARRAY_A);
    $sql('CREATE TABLE shop_x_options(option_name text PRIMARY KEY,option_value text)');
    $sql('CREATE TABLE shop_x_posts(ID integer PRIMARY KEY,post_type text)');
    $sql('CREATE TABLE shop_x_term_taxonomy(term_id int,taxonomy text)');
    foreach (['post','term'] as $type) $sql("CREATE TABLE shop_x_{$type}meta(meta_id integer PRIMARY KEY,{$type}_id int,meta_key text,meta_value text)");
    $req=['source_id'=>'77777777-7777-4777-8777-777777777777','run'=>'88888888-8888-4888-8888-888888888888',
        'module'=>'search-listings','source'=>'yoast','scopes'=>['imports.read','imports.write'],'upper'=>null,'after'=>0,'first'=>2];
    $call=static fn($changes=[])=>\Merqa\Migrator\page(new WP_REST_Request($changes+$req));
    $page=static function ($changes=[]) use ($call) {
        $res=$call($changes);
        check($res instanceof WP_REST_Response,'page refused: '.($res->code??''));
        return $res->data['page'];
    };
    check($page()['reason']==='source_missing','missing Yoast');
    $sql("INSERT INTO shop_x_posts VALUES(7,'product'),(10,'page'),(19,'post'),(101,'shop_order')");
    $sql("INSERT INTO shop_x_term_taxonomy VALUES(7,'product_cat'),(25,'product_cat'),(92,'product_tag')");
    $sql("INSERT INTO shop_x_postmeta VALUES(1,7,'_yoast_wpseo_title','First title'),(3,7,'_yoast_wpseo_title','duplicate'),
        (4,7,'_yoast_wpseo_canonical','private canon'),(5,7,'_merqa_seo_title','private v1'),(6,101,'_yoast_wpseo_title','private order'),
        (7,19,'_yoast_wpseo_metadesc','%%unknown%%')");
    $tax=serialize(['product_cat'=>[25=>['wpseo_noindex'=>'noindex'],7=>['wpseo_desc'=>'Cat description','wpseo_title'=>'Category']],
        'merqa_collection'=>[99=>['wpseo_title'=>'private v1']]]);
    $sql($wpdb->prepare('INSERT INTO shop_x_options VALUES (%s,%s)','wpseo_taxonomy_meta',$tax));
    $a=$page();
    check([$a['upper'],$a['term_upper'],$a['after'],$a['position'],$a['done']] === [19,25,7,4,false],'Yoast post and term share ID');
    check($a['items'][0]['text']==='First title' && $a['items'][1]['reason']==='canonical' && !isset($a['items'][1]['text']),'explicit values only');
    $window=['upper'=>19,'term_upper'=>25,'after'=>7,'position'=>4];
    $sql("INSERT INTO shop_x_posts VALUES(20,'post')");
    $sql("INSERT INTO shop_x_postmeta VALUES(9,20,'_yoast_wpseo_title','above post bound')");
    $b=$page($window);
    check($b===$page($window) && array_column($b['items'],'key')===['product_cat:7','product_cat:7'] && array_column($b['items'],'text')===['Category','Cat description'],'stable category page');
    $c=$page(['upper'=>19,'term_upper'=>25,'after'=>7]);
    check($c['done'] && array_column($c['items'],'reason')===['template','noindex'] && !array_column($c['items'],'text'),'frozen independent bounds and skipped values');
    $sql("UPDATE shop_x_options SET option_value='broken'");
    check($call($window)->code==='unreadable_source','corrupt option must refuse whole page');
    $sql("UPDATE shop_x_options SET option_value=replace(hex(zeroblob(2097153)),'0','x')");
    check($call($window)->code==='unreadable_source','oversized taxonomy option');
    $sql("DELETE FROM shop_x_options");
    check($call($window)->code==='source_missing','lost Yoast categories');
    echo "PASS Yoast search-listings bounded source pages\n";
    $rank=['source'=>'rank-math'];
    check($page($rank)['reason']==='source_missing','unrelated Yoast rows are not a Rank Math source');
    $sql("INSERT INTO shop_x_termmeta VALUES(31,7,'rank_math_title','Rank category'),(32,7,'rank_math_robots','broken'),
        (33,92,'rank_math_title','private tag'),(34,25,'rank_math_description','%customfield(secret)%')");
    $robots=serialize(['noindex','nofollow']);
    $sql("INSERT INTO shop_x_postmeta VALUES(30,7,'rank_math_robots','$robots'),(31,10,'rank_math_description','Page summary'),
        (32,19,'rank_math_title','".str_repeat('x',4097)."')");
    $a=$page($rank);
    check([$a['upper'],$a['term_upper'],$a['position']] === [19,25,5] && $a['items'][0]['reason']==='noindex' && $a['items'][1]['text']==='Rank category','Rank Math robots and term');
    $b=$page($rank+['upper'=>19,'term_upper'=>25,'after'=>7,'position'=>5,'first'=>4]);
    check($b['done'] && array_column($b['items'],'reason')===['unreadable_source','','unreadable_source','template'] && array_column($b['items'],'text')===['Page summary'],'Rank Math resume excludes damaged and private data');
    foreach ([['source'=>'rank-math-redirections'],['module'=>'redirects'],['url'=>'elsewhere'],['scopes'=>['imports.read']],['upper'=>19],['term_upper'=>25]] as $invalid) {
        check($call($invalid)->code==='invalid_page','refuse wrong source, scopes or window');
    }
    $sql("UPDATE shop_x_postmeta SET meta_value='\u{3000}' WHERE meta_id=31");
    check($page($rank+['after'=>7,'upper'=>19,'term_upper'=>25,'first'=>1])['items'][0]['reason']==='empty_field','Unicode blank must not fail an entire Go page');
    echo "PASS Rank Math search-listings bounded source pages\n";
    foreach (['yoast'=>['WPSEO_VERSION','_yoast_wpseo_title','%%title%%'],'rank-math'=>['RANK_MATH_VERSION','rank_math_title','%title%']] as $source=>[$constant,$key,$template]) {
        $sql("INSERT INTO shop_x_postmeta(post_id,meta_key,meta_value) VALUES (10,'$key','$template')");
        $req10=['source'=>$source,'after'=>9,'upper'=>19,'term_upper'=>25,'first'=>1];
        // Yoast's taxonomy option was removed above: it had no categories at this new discovery.
        if ($source==='yoast') $req10['term_upper']=0;
        check($page($req10)['items'][0]['reason']==='template','inactive template');
        define($constant,'fixture');
        check($page($req10)['items'][0]['text']==='Post 10','active native title resolver');
        $private=$source==='yoast'?'%%cf_private%%':'%customfield(private)%';
        $sql("UPDATE shop_x_postmeta SET meta_value='$template $private' WHERE post_id=10 AND meta_key='$key'");
        check($page($req10)['items'][0]['reason']==='template','do not resolve mixed private templates');
    }
    echo "PASS allowlisted active and inactive template fixtures\n";
} finally { unlink($db); }

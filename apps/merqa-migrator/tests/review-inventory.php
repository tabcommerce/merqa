<?php
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH',__DIR__);
define('ARRAY_A','ARRAY_A');
function add_action(...$args) {}
function get_plugins() { global $plugins; return $plugins; }
class WP_Error { public function __construct(public $code, public $message, public $data) {} }
class WP_REST_Response { public function __construct(public $data, public $status, public $headers) {} }
class WP_REST_Request {
    public function __construct(public $body) {}
    public function get_json_params() { return $this->body; }
    public function get_query_params() { return []; }
}
require __DIR__.'/SourceFixture.php';
require dirname(__DIR__).'/merqa-migrator.php';
$db=tempnam(sys_get_temp_dir(),'merqa-reviews');
try {
    $wpdb=new SourceFixture($db);
    $sql=static fn($q)=>$wpdb->get_results($q,ARRAY_A);
    $req=['source_id'=>'77777777-7777-4777-8777-777777777777','run'=>'88888888-8888-4888-8888-888888888888',
        'module'=>'review-details','source'=>'site-reviews','scopes'=>['imports.read','imports.write'],'upper'=>null,'after'=>0,'first'=>1];
    $call=static fn($extra=[])=>\Merqa\Migrator\page(new WP_REST_Request($extra+$req));
    $page=static function ($extra=[]) use ($call) {
        $res=$call($extra);
        check($res instanceof WP_REST_Response,'review source page refused: '.($res->code??''));
        return $res->data['page'];
    };
    check($page()['reason']==='source_missing','absent Site Reviews');
    foreach (['glsr_ratings(ID integer PRIMARY KEY,review_id integer)', 'glsr_assigned_posts(rating_id integer,post_id integer)',
        'posts(ID integer PRIMARY KEY,post_type text,post_content text)'] as $ddl) $sql('CREATE TABLE shop_x_'.$ddl);
    $sql("INSERT INTO shop_x_posts VALUES (3,'product',''),(5,'product',''),(6,'page',''),(8,'site-review','PRIVATE'),(13,'site-review','PRIVATE'),(20,'site-review','PRIVATE'),(23,'post','PRIVATE')");
    $sql('INSERT INTO shop_x_glsr_ratings VALUES (1,8),(2,13),(3,20),(4,23)');
    $sql('INSERT INTO shop_x_glsr_assigned_posts VALUES (1,5),(1,3),(1,5),(2,6),(3,3),(4,3)');
    $a=$page();
    check([$a['after'],$a['upper'],$a['done']] === [8,20,false],'keyset must count distinct product-assigned review posts');
    $sql("INSERT INTO shop_x_posts VALUES (30,'site-review','PRIVATE')");
    $sql('INSERT INTO shop_x_glsr_ratings VALUES (5,30)'); $sql('INSERT INTO shop_x_glsr_assigned_posts VALUES (5,3)');
    $b=$page(['after'=>8,'upper'=>20]);
    check($b['done'] && $b['after']===20 && count($b['items'])===1,'resume ignored frozen review IDs');
    foreach ([$a,$b] as $p) {
        $row=$p['items'][0]; $version=$row['version']; unset($row['version']);
        check($row===['key'=>'site_review:'.$p['after'],'field'=>'record','reason'=>'review_file_import'] && preg_match('/^[0-9a-f]{64}$/D',$version),'claimed native comment or leaked private data');
    }
    $sql('DROP TABLE shop_x_glsr_assigned_posts');
    check($call(['after'=>8,'upper'=>20])->code==='source_missing','partial schema marked complete');
    $plugins=['woocommerce-product-reviews-pro/woocommerce-product-reviews-pro.php'=>['Name'=>'Product Reviews Pro','Version'=>'1.0']];
    $pro=['source'=>'reviews-pro']; $p=$page($pro);
    check($p['done'] && $p['upper']===1 && $p['items'][0]['key']==='plugin:1' && $p['items'][0]['field']==='schema' && $p['items'][0]['reason']==='unsupported','invented proprietary field layout');
    $plugins=[];
    check($page($pro)['reason']==='source_missing' && $call($pro+['upper'=>1])->code==='source_missing','missing Reviews Pro');
    echo "PASS reason-only review inventories: file import, bounded distinct identities, no proprietary schema\n";
} finally { unlink($db); }

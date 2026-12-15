<?php
// Exercise the plugin callback against relational fixtures. s1 covers WP authentication and uninstall.
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH',__DIR__);
define('ARRAY_A','ARRAY_A');
function add_action(...$args) {}
function is_serialized($v) { return $v==='b:0;' || @unserialize($v,['allowed_classes'=>false])!==false; }
class WP_Error { public function __construct(public $code, public $message, public $data) {} }
class WP_REST_Response { public function __construct(public $data, public $status, public $headers) {} }
class WP_REST_Request {
    public function __construct(public $body) {}
    public function get_json_params() { return $this->body; }
    public function get_query_params() { return []; }
}
require __DIR__.'/SourceFixture.php';
require dirname(__DIR__).'/merqa-migrator.php';
$db=tempnam(sys_get_temp_dir(),'merqa-wpml');
try {
    $wpdb=new SourceFixture($db);
    $sql=static fn($q)=>$wpdb->get_results($q,ARRAY_A);
    foreach (['options(option_name text PRIMARY KEY,option_value text)','posts(ID integer PRIMARY KEY,post_type text,post_status text,post_password text,post_title text,post_content text,post_excerpt text,post_name text)',
        'postmeta(meta_id integer PRIMARY KEY,post_id int,meta_key text,meta_value text)','terms(term_id integer PRIMARY KEY,name text,slug text)',
        'term_taxonomy(term_taxonomy_id integer PRIMARY KEY,term_id int,taxonomy text,description text)'] as $ddl) $sql('CREATE TABLE shop_x_'.$ddl);
    $req=['source_id'=>'77777777-7777-4777-8777-777777777777','run'=>'88888888-8888-4888-8888-888888888888',
        'module'=>'translations','source'=>'wpml','scopes'=>['imports.read','imports.write'],'upper'=>null,'after'=>0,'first'=>50];
    $call=static fn($window=[])=>\Merqa\Migrator\page(new WP_REST_Request($window+$req));
    $page=static function ($window=[]) use ($call) {
        $res=$call($window);
        check($res instanceof WP_REST_Response,'WPML page refused: '.($res->code??''));
        $p=$res->data['page'];
        check(!str_contains(json_encode($p),'PRIVATE') && !array_column($p['items'],'text') && !array_column($p['items'],'value'),'source content crossed preview boundary');
        return $p;
    };
    check($page()['reason']==='source_missing','missing WPML');
    $sql('CREATE TABLE shop_x_icl_translations(translation_id integer PRIMARY KEY,element_type text,element_id int,trid int,language_code text,source_language_code text)');
    $sql('CREATE INDEX tr_group ON shop_x_icl_translations(trid,element_type,source_language_code)');
    $sql('CREATE TABLE shop_x_icl_strings(id integer PRIMARY KEY,value text)');
    $sql('CREATE TABLE shop_x_icl_languages(code text PRIMARY KEY,default_locale text)');
    $sql("INSERT INTO shop_x_icl_languages VALUES ('fr','fr_CA')");
    $sql("INSERT INTO shop_x_icl_strings VALUES (7,'PRIVATE string')");
    $sql("INSERT INTO shop_x_icl_translations VALUES (1,'post_product',50,91,'en',NULL),(7,'post_product',51,91,'fr','en'),
        (4,'tax_product_cat',80,2,'en',NULL),(8,'tax_product_cat',81,2,'fr','en'),(9,'post_page',51,800,'fr','en'),(10,'post_shop_order',51,800,'fr','en')");
    $sql("INSERT INTO shop_x_posts VALUES (50,'product','publish','','Original','','','original'),(51,'product','publish','','PRIVATE title','PRIVATE body','','chemise')");
    $sql("INSERT INTO shop_x_terms VALUES (500,'Original','original'),(501,'PRIVATE term','robes')");
    $sql("INSERT INTO shop_x_term_taxonomy VALUES (80,500,'product_cat',''),(81,501,'product_cat','PRIVATE category')");
    $sql("INSERT INTO shop_x_postmeta VALUES (1,51,'_merqa_seo_title','PRIVATE v1'),(2,51,'_yoast_wpseo_title','Yoast'),(3,51,'rank_math_title','Rank'),(4,51,'rank_math_description','%title%'),(7,51,'_regular_price_EUR','PRIVATE amount')");
    $sql($wpdb->prepare('INSERT INTO shop_x_options VALUES (%s,%s),(%s,%s)','icl_sitepress_settings',serialize(['default_language'=>'en','language_negotiation_type'=>3]),'_wcml_settings',serialize(['enable_multi_currency'=>1,'currency_options'=>['USD'=>['rate'=>'PRIVATE rate']]])));
    $wpdb->readOnly=true;
    $written=\Merqa\Migrator\Export::read('translations',0,50);
    $wpdb->readOnly=false;
    check(count($written['items'])===2 && $written['items'][0]['original']===50
        && $written['items'][0]['fields'][0]===['name'=>'title','source'=>'Original','value'=>'PRIVATE title']
        && $written['items'][1]['original']===500,'paired original values and translated fields');
    $all=$page(); $items=$all['items']; $window=['upper'=>$all['upper'],'wpml_bounds'=>$all['wpml_bounds']];
    check($all['done'] && $window===['upper'=>10,'wpml_bounds'=>['strings'=>7,'prices'=>7,'settings'=>13994]],'independent source bounds');
    $group=static fn($items,$key)=>array_column(array_filter($items,static fn($r)=>$r['key']===$key),'reason','field');
    check($group($items,'product:7')===['title'=>'target_unverified','description'=>'target_unverified','short_description'=>'empty_field','slug'=>'target_unverified','seo_title'=>'seo_conflict','seo_description'=>'template'],'product fields or SEO conflict');
    check($group($items,'product_cat:8')===array_fill_keys(['title','description','slug'],'target_unverified'),'taxonomy identities are not term IDs');
    check($group($items,'wpml_string:7')===['string'=>'string_unmapped'] && $group($items,'wcml_price:7')===['EUR'=>'inventory_only'],'price and string collision');
    check($group($items,'wpml_setting:1')===['parameter'=>'inventory_only'] && $group($items,'wpml_setting:2')===['multicurrency_on'=>'inventory_only'] && $group($items,'wpml_setting:13994')===['USD'=>'inventory_only'],'safe WCML inventory');
    check($group($items,'unsupported:10')===['object'=>'unsupported'] && $group($items,'page:9')===array_fill_keys(['title','content','slug'],'source_removed'),'missing/unsupported group');
    $version=static fn($rows,$key,$field)=>array_values(array_filter($rows,static fn($r)=>$r['key']===$key && $r['field']===$field))[0]['version'];
    $p=$page(['first'=>5]);
    check([$p['after'],$p['position'],$p['done']] === [7,3,false],'partial field checkpoint');
    $sql("INSERT INTO shop_x_icl_strings VALUES (11,'PRIVATE new string')");
    $rest=$page(['after'=>7,'position'=>3]+$window);
    check(array_merge($p['items'],$rest['items'])===$items,'resume after partial row and ignore insert above frozen string bound');
    $sql("UPDATE shop_x_posts SET post_title='PRIVATE edited' WHERE ID=51");
    $changed=$page($window)['items'];
    check($version($items,'product:7','title')!==$version($changed,'product:7','title') && $version($items,'product:7','slug')===$version($changed,'product:7','slug'),'stable field-specific source version');
    $sql("UPDATE shop_x_posts SET post_password='PRIVATE password' WHERE ID=51");
    check(array_unique(array_values($group($page($window)['items'],'product:7')))===['unpublished'],'protected post');
    $sql("INSERT INTO shop_x_icl_translations VALUES (12,'post_product',99,91,'de',NULL)");
    check(array_unique(array_values($group($page($window)['items'],'product:7')))===['unreadable_source'],'multiple originals');
    $sql("INSERT INTO shop_x_icl_translations VALUES (13,'tax_pa_color',82,3,'en',NULL),(14,'tax_pa_color',83,3,'fr','en')");
    $sql("INSERT INTO shop_x_term_taxonomy VALUES (82,500,'pa_color',''),(83,501,'pa_color','')");
    $sql('ALTER TABLE shop_x_icl_strings ADD COLUMN context text');
    $sql('ALTER TABLE shop_x_icl_strings ADD COLUMN name text');
    $sql("INSERT INTO shop_x_icl_strings VALUES (12,'Colour','woocommerce','pa_color')");
    $sql('CREATE TABLE shop_x_icl_string_translations(string_id integer PRIMARY KEY,language text,value text,status int)');
    $sql("INSERT INTO shop_x_icl_string_translations VALUES (12,'fr','Couleur',10)");
    $wpdb->readOnly=true;
    $term=\Merqa\Migrator\Export::read('translations',12,50)['items'][0];
    check($term['original']===82 && $term['fields'][0]['value']==='PRIVATE term','attribute taxonomy identity');
    $rows=[['id'=>82,'taxonomy'=>'pa_color'],['id'=>83,'taxonomy'=>'pa_color']];
    \Merqa\Migrator\WPML::markTranslated('terms',$rows);
    check($rows[1]['translated'] && $rows[0]['taxonomy_labels']===[['locale'=>'fr_CA','value'=>'Couleur']],'matched taxonomy label');
    $wpdb->readOnly=false;
    $sql("INSERT INTO shop_x_icl_strings VALUES (13,'PRIVATE ambiguous','woocommerce','attribute_label_color')");
    $rows=[['id'=>82,'taxonomy'=>'pa_color']];
    $wpdb->readOnly=true;
    \Merqa\Migrator\WPML::markTranslated('terms',$rows);
    check(!isset($rows[0]['taxonomy_labels']),'ambiguous attribute registration leaked');
    $wpdb->readOnly=false;
    $sql('DROP TABLE shop_x_icl_strings');
    check($call($window)->code==='source_missing','lost string source did not fail closed');
    $sql("UPDATE shop_x_options SET option_value='broken' WHERE option_name='_wcml_settings'");
    check($call()->code==='unreadable_source','corrupt settings');
    foreach ([['upper'=>10],['wpml_bounds'=>$window['wpml_bounds']],['overwrite'=>true],['destination'=>'fr_FR'],['module'=>'redirects'],['scopes'=>['imports.read']]] as $bad) check($call($bad)->code==='invalid_page','unexpected signed arguments');
    echo "PASS WPML bounded field and inventory pages; independent resume; no source content or target assumptions\n";
} finally { unlink($db); }

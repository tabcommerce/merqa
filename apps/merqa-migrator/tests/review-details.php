<?php
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH',__DIR__);
define('ARRAY_A','ARRAY_A');
function add_action(...$args) {}
function get_plugins() { global $plugins; return $plugins; }
// This fixture has no wp-config keys, so the reader falls back to the secrets WordPress keeps in its options.
function get_site_option($name,$default=false) { global $siteKeys; return $siteKeys[$name] ?? $default; }
class WP_Error { public function __construct(public $code, public $message, public $data) {} }
class WP_REST_Response { public function __construct(public $data, public $status, public $headers) {} }
class WP_REST_Request {
    public function __construct(public $body) {}
    public function get_json_params() { return $this->body; }
    public function get_query_params() { return []; }
}
require __DIR__.'/SourceFixture.php';
require dirname(__DIR__).'/merqa-migrator.php';
$db=tempnam(sys_get_temp_dir(),'merqa-review-details');
try {
    $wpdb=new SourceFixture($db);
    $sql=static fn($q)=>$wpdb->get_results($q,ARRAY_A);
    $req=['source_id'=>'77777777-7777-4777-8777-777777777777','run'=>'88888888-8888-4888-8888-888888888888',
        'module'=>'review-details','source'=>'cusrev','scopes'=>['imports.read','imports.write'],'upper'=>null,'after'=>0,'first'=>2];
    $call=static fn($extra=[])=>\Merqa\Migrator\page(new WP_REST_Request($extra+$req));
    $page=static function ($extra=[]) use ($call) {
        $res=$call($extra);
        check($res instanceof WP_REST_Response,'review details page refused: '.($res->code??''));
        return $res->data['page'];
    };
    $rows=static fn($p)=>array_map(static fn($i)=>$i['key'].' '.$i['field'].' '.$i['reason'],$p['items']);
    // RTRIM models MySQL PAD SPACE equality for the password column.
    foreach (['posts(ID integer PRIMARY KEY,post_type text,post_parent int,post_title text,post_modified_gmt text,post_status text DEFAULT "publish",post_password text COLLATE RTRIM DEFAULT "")',
        'comments(comment_ID integer PRIMARY KEY,comment_post_ID int,comment_type text,comment_parent int,comment_content text,comment_approved text DEFAULT "1")',
        'commentmeta(meta_id integer PRIMARY KEY,comment_id int,meta_key text,meta_value text)',
        'postmeta(meta_id integer PRIMARY KEY,post_id int,meta_key text,meta_value text)'] as $ddl) $sql('CREATE TABLE shop_x_'.$ddl);
    $plugins=[]; $siteKeys=[];
    check($page()['reason']==='source_missing' && $page(['source'=>'yith'])['reason']==='source_missing','absent plugins');
    $sql("INSERT INTO shop_x_posts(ID,post_type,post_parent,post_title,post_modified_gmt) VALUES (3,'product',0,'Shirt',''),(4,'page',0,'About','')");
    // 10: every CusRev field; 11: a plain review; 12: a reply; 13: a question; 14: a review of a page; 15: too many files.
    $sql("INSERT INTO shop_x_comments(comment_ID,comment_post_ID,comment_type,comment_parent,comment_content) VALUES (10,3,'review',0,'PRIVATE BODY'),(11,3,'review',0,'PRIVATE'),(12,3,'review',10,'PRIVATE'),
        (13,3,'cr_qna',0,'PRIVATE'),(14,4,'review',0,'PRIVATE'),(15,3,'review',0,'PRIVATE')");
    $sql("INSERT INTO shop_x_commentmeta(comment_id,meta_key,meta_value) VALUES (10,'cr_rev_title','PRIVATE TITLE'),(10,'ivole_review_image2','71'),
        (10,'ivole_review_video2','72'),(10,'ivole_review_votes','a:0:{}'),(10,'ivole_c_questions','x'),(10,'ivole_review_image','https://cdn.example/a.jpg'),
        (12,'cr_rev_title','reply'),(14,'cr_rev_title','page'),(15,'cr_rev_title','".str_repeat('x',201)."')");
    for ($i=0;$i<9;$i++) $sql("INSERT INTO shop_x_commentmeta(comment_id,meta_key,meta_value) VALUES (15,'ivole_review_image2','8$i')");
    check($call()->code==='unreadable_source','a site without secret keys has no safe change detection');
    $siteKeys=['auth_key'=>str_repeat('k',40),'auth_salt'=>'put your unique phrase here'];
    $a=$page();
    // What anyone holding the receipt could compute from a guessed title must not be the version.
    $guess=hash('sha256','PRIVATE TITLE');
    foreach ([$guess,hash('sha256',json_encode(['key'=>'review:10','field'=>'title','reason'=>'target_unverified'])."\n".$guess)] as $public) {
        check(!str_contains(json_encode($a),$public),'a guessable title fingerprint left the site');
    }
    $siteKeys['auth_key']=str_repeat('m',40);
    check($page()['items'][0]['version']!==$a['items'][0]['version'],'the version does not depend on the site key');
    $siteKeys['auth_key']=str_repeat('k',40);
    check([$a['upper'],$a['after'],$a['position'],$a['done']]===[15,10,2,false] && $rows($a)===['review:10 title target_unverified','review:10 media target_unverified'],'first fields of one review');
    check($a==$page(['upper'=>15]),'retry is stable');
    check(!array_key_exists('review_title',$a['items'][0]),'dry run disclosed a title');
    $opening=$page(['upper'=>15,'open_review_titles'=>true]);
    $proof=$opening['items'][0]['review_title']??[];
    check(($proof['text']??null)==='PRIVATE TITLE' && ($proof['product_id']??null)===3 && isset($proof['witness']), 'apply did not open its title');
    unset($opening['items'][0]['review_title']);
    check($a===$opening,'apply changed the page excluding the opening');
    check($call(['open_review_titles'=>true])->code==='invalid_page','discovery opened review titles');
    $sql("UPDATE shop_x_posts SET post_password=CHAR(32,32,32) WHERE ID=3");
    $private=$page(['upper'=>15,'open_review_titles'=>true]);
    check($private['items'][0]['reason']==='source_private' && !isset($private['items'][0]['review_title']), 'apply disclosed a title from a product with a space-only password');
    $sql("UPDATE shop_x_posts SET post_password='' WHERE ID=3");
    $sql("UPDATE shop_x_commentmeta SET meta_value='A".str_repeat(' ',2048)."Z' WHERE comment_id=10 AND meta_key='cr_rev_title'");
    $oversized=$page(['upper'=>15,'open_review_titles'=>true]);
    check($oversized['items'][0]['reason']==='unsupported' && !isset($oversized['items'][0]['review_title']), 'apply opened a truncated title');
    $sql("UPDATE shop_x_commentmeta SET meta_value='PRIVATE TITLE' WHERE comment_id=10 AND meta_key='cr_rev_title'");
    $b=$page(['upper'=>15,'after'=>10,'position'=>2,'first'=>4]);
    check($rows($b)===['review:10 votes review_votes','review:10 criteria review_criteria','review:10 external_media review_external_media','question:13 qa review_qa']
        && [$b['after'],$b['position'],$b['done']]===[13,0,false],'resume inside a review, then the question stream');
    $sql("INSERT INTO shop_x_comments(comment_ID,comment_post_ID,comment_type,comment_parent,comment_content) VALUES (40,3,'review',0,'late')"); $sql("INSERT INTO shop_x_commentmeta(comment_id,meta_key,meta_value) VALUES (40,'cr_rev_title','late')");
    $c=$page(['upper'=>15,'after'=>13]);
    check($c['done'] && $rows($c)===['review:15 title unreadable_source','review:15 media review_media_limit'],'row-count limit precedes decoding; frozen bound');
    $old=$a['items'][1]['version'];
    $sql("UPDATE shop_x_commentmeta SET meta_value='73' WHERE comment_id=10 AND meta_key='ivole_review_image2'");
    check($page(['upper'=>15])['items'][1]['version']!==$old && $page(['upper'=>15])['items'][0]['version']===$a['items'][0]['version'],'version binds the changed field only');
    $sql("UPDATE shop_x_commentmeta SET meta_value='https://cdn.example/b.jpg' WHERE comment_id=10 AND meta_key='ivole_review_image2'");
    check($page(['upper'=>15])['items'][1]['reason']==='review_external_media','remote file is not a local attachment');
    foreach ([$a,$b,$c] as $p) check(!str_contains(json_encode($p),'PRIVATE') && !str_contains(json_encode($p),'cdn.example'),'leaked review content');

    $vt=['source'=>'villatheme'];
    $sql("INSERT INTO shop_x_commentmeta(comment_id,meta_key,meta_value) VALUES (11,'reviews-images','".serialize([81,'82'])."'),(40,'reviews-images','".serialize(range(1,7))."')");
    $v=$page($vt);
    check($v['done'] && $v['upper']===40 && $rows($v)===['review:11 media target_unverified','review:40 media review_media_limit'],'Photo Reviews lists');

    $y=['source'=>'yith'];
    // 50: linked to native review 10 of product 3; 51: its reply; 52: no native review; 53: linked to another product's review.
    $sql("INSERT INTO shop_x_posts(ID,post_type,post_parent,post_title,post_modified_gmt) VALUES (50,'ywar_reviews',0,'PRIVATE YITH','2026-01-01'),(51,'ywar_reviews',50,'','2026-01-02'),(52,'ywar_reviews',0,'PRIVATE','2026-01-01'),(53,'ywar_reviews',0,'PRIVATE','2026-01-01')");
    $sql("INSERT INTO shop_x_postmeta(post_id,meta_key,meta_value) VALUES (50,'_ywar_comment_id','10'),(50,'_ywar_product_id','3'),(50,'_ywar_thumb_ids','".serialize([91])."'),
        (50,'_ywar_upvotes_count','2'),(53,'_ywar_comment_id','10'),(53,'_ywar_product_id','4')");
    $p=$page($y+['first'=>10]);
    check($p['done'] && $p['upper']===53 && $rows($p)===['yith_review:50 title target_unverified','yith_review:50 media target_unverified','yith_review:50 reply target_unverified',
        'yith_review:50 votes review_votes','yith_review:52 record review_file_import','yith_review:53 record review_file_import'] && !str_contains(json_encode($p),'PRIVATE'),'YITH claims a native review only for the recorded product');
    $version=$p['items'][2]['version'];
    $sql("UPDATE shop_x_posts SET post_modified_gmt='2026-02-01' WHERE ID=51");
    check($page($y+['first'=>10])['items'][2]['version']!==$version,'edited reply changes its version');
    $q=$page($y+['upper'=>53,'after'=>50,'position'=>3,'first'=>1]);
    check($rows($q)===['yith_review:50 votes review_votes'] && [$q['after'],$q['position'],$q['done']]===[50,0,false],'resume after the reply slot');
    foreach ([['position'=>9,'after'=>5,'upper'=>53],['position'=>1],['module'=>'redirects'],['scopes'=>['imports.read']]] as $invalid) check($call($y+$invalid)->code==='invalid_page','refuse a wrong window');
    echo "PASS review detail fields: CusRev, Photo Reviews and YITH identities, resume and limits; no review content\n";
} finally { unlink($db); }

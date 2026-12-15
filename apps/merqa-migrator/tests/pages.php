<?php
// php pages.php
// Prints one JSON line per answer of every reader, paged the way the platform pages them: a
// discovery read that fixes the bounds, then windows of $first slots. The Go test
// TestPHPReaderPagesPassThePlatformValidator feeds every line to the platform's page validator and
// searches it for the private values staged below. Every value that must stay on the site contains
// "PRIVATE", "private@" or the address 203.0.113.9.
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH',__DIR__);
define('ARRAY_A','ARRAY_A');
define('WP_PLUGIN_DIR',__DIR__);
define('WPSEO_VERSION','26.0');
define('RANK_MATH_VERSION','1.0.250');
define('AUTH_KEY','fixture site key that never leaves this process 0123456789');
function get_site_option($name,$default=false) { return $default; }
function get_post($id) { return (object)['ID'=>$id]; }
function is_wp_error($value) { return $value instanceof WP_Error; }
function add_action(...$args) {}
function get_plugins() { global $plugins; return $plugins; }
function get_option($name,$default=false) { global $active; return $name==='active_plugins' ? $active : $default; }
function is_multisite() { return false; }
function has_filter($hook) { return false; }
function add_filter(...$args) {}
function remove_filter(...$args) {}
function is_serialized($v) { return $v==='b:0;' || @unserialize($v,['allowed_classes'=>false])!==false; }
function wpseo_replace_vars($template,$ctx) { return $template; }
class FixtureRankVars { public $remove_non_replaced=true; public function setup() {} }
function rank_math() { static $plugin; return $plugin ??= (object)['variables'=>new FixtureRankVars()]; }
class FixtureRankHelper { public static function replace_vars($template,$ctx) { return $template; } }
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
$db=tempnam(sys_get_temp_dir(),'merqa-pages');
try {
    $wpdb=new SourceFixture($db);
    $wpdb->glsr_ratings='shop_x_glsr_ratings';
    $sql=static fn($q)=>$wpdb->get_results($q,ARRAY_A);
    foreach (['options(option_name text PRIMARY KEY,option_value text)',
        'posts(ID integer PRIMARY KEY,post_type text,post_status text,post_parent int,post_author int,post_title text,post_content text,post_modified_gmt text,
            post_password text,post_excerpt text,post_name text)',
        'postmeta(meta_id integer PRIMARY KEY,post_id int,meta_key text,meta_value text)','termmeta(meta_id integer PRIMARY KEY,term_id int,meta_key text,meta_value text)',
        'terms(term_id integer PRIMARY KEY,name text,slug text)','term_taxonomy(term_taxonomy_id integer PRIMARY KEY,term_id int,taxonomy text,description text)',
        'redirection_groups(id integer PRIMARY KEY,status text)',
        'redirection_items(id integer PRIMARY KEY,group_id int,status text,regex int,match_type text,match_data text,action_type text,action_code int,url text,action_data text)',
        'rank_math_redirections(id integer PRIMARY KEY,sources text,status text,url_to text,header_code int)',
        'icl_translations(translation_id integer PRIMARY KEY,element_type text,element_id int,trid int,language_code text,source_language_code text)',
        'icl_strings(id integer PRIMARY KEY,value text)','icl_languages(code text PRIMARY KEY,default_locale text)',
        'comments(comment_ID integer PRIMARY KEY,comment_post_ID int,comment_type text,comment_parent int,comment_approved text,user_id int,
            comment_author text,comment_author_email text,comment_author_url text,comment_author_IP text,comment_agent text,comment_content text)',
        'commentmeta(meta_id integer PRIMARY KEY,comment_id int,meta_key text,meta_value text)',
        'glsr_ratings(ID integer PRIMARY KEY,review_id int)','glsr_assigned_posts(ID integer PRIMARY KEY,rating_id int,post_id int)'] as $ddl) $sql('CREATE TABLE shop_x_'.$ddl);
    $sql('CREATE INDEX tr_group ON shop_x_icl_translations(trid,element_type,source_language_code)');
    $option=static fn($name,$value)=>$sql($wpdb->prepare('INSERT INTO shop_x_options VALUES (%s,%s)',$name,is_string($value)?$value:serialize($value)));
    $comment=static fn($id,$post,$type,$parent)=>$sql($wpdb->prepare("INSERT INTO shop_x_comments VALUES (%d,%d,%s,%d,'0',7,
        'PRIVATE AUTHOR','private@example.test','https://PRIVATE.example/author','203.0.113.9','PRIVATE AGENT','PRIVATE BODY')",$id,$post,$type,$parent));
    $cmeta=static fn($id,$key,$value)=>$sql($wpdb->prepare('INSERT INTO shop_x_commentmeta(comment_id,meta_key,meta_value) VALUES (%d,%s,%s)',$id,$key,$value));
    $post=static fn($id,$type,$parent,$title)=>$sql($wpdb->prepare("INSERT INTO shop_x_posts VALUES (%d,%s,'publish',%d,7,%s,'PRIVATE CONTENT','2026-01-01 00:00:00','','PRIVATE EXCERPT',%s)",$id,$type,$parent,$title,'slug-'.$id));
    $pmeta=static fn($id,$key,$value)=>$sql($wpdb->prepare('INSERT INTO shop_x_postmeta(post_id,meta_key,meta_value) VALUES (%d,%s,%s)',$id,$key,$value));

    $post(3,'product',0,'Shirt'); $post(4,'page',0,'About');
    // 10: every CusRev field. 11: Photo Reviews files. 12: a reply. 13: a question. 15: too many files.
    $comment(10,3,'review',0); $comment(11,3,'review',0); $comment(12,3,'review',10); $comment(13,3,'cr_qna',0); $comment(15,3,'review',0);
    $sql("UPDATE shop_x_comments SET comment_approved='1' WHERE comment_ID=10");
    foreach (['cr_rev_title'=>'An authorized title café','ivole_review_image2'=>'71','ivole_review_video2'=>'72','ivole_review_votes'=>'a:0:{}','ivole_c_questions'=>'PRIVATE CRITERIA',
        'ivole_review_image'=>'https://PRIVATE.example/a.jpg'] as $key=>$value) $cmeta(10,$key,$value);
    $cmeta(12,'cr_rev_title','PRIVATE REPLY TITLE');
    for ($i=0;$i<9;$i++) $cmeta(15,'ivole_review_image2','8'.$i);
    $cmeta(11,'reviews-images',serialize([81,'82']));
    // 50: a YITH review of native review 10 with a reply. 52: a YITH review without a native review.
    $post(50,'ywar_reviews',0,'PRIVATE YITH TITLE'); $post(51,'ywar_reviews',50,''); $post(52,'ywar_reviews',0,'PRIVATE YITH TITLE');
    foreach (['_ywar_comment_id'=>'10','_ywar_product_id'=>'3','_ywar_thumb_ids'=>serialize([91]),'_ywar_upvotes_count'=>'2'] as $key=>$value) $pmeta(50,$key,$value);
    // 60 and 61: standalone Site Reviews records assigned to the product.
    $post(60,'site-review',0,'PRIVATE STANDALONE'); $post(61,'site-review',0,'PRIVATE STANDALONE');
    $sql('INSERT INTO shop_x_glsr_ratings VALUES (7,60),(8,61)'); $sql('INSERT INTO shop_x_glsr_assigned_posts VALUES (1,7,3),(2,7,3),(3,8,3)');
    $option('gtm4wp-options',['gtm-code'=>'GTM-ABCD','private'=>'PRIVATE']);
    $option('facebook_config',['pixel_id'=>'123456','access_token'=>'PRIVATE-TOKEN']);
    $option('woocommerce_ga_id','G-PRIVATE1');
    $option('wpseo',['googleverify'=>'abc_DEF-1']);
    $option('gla_merchant_id','PRIVATE-12345');
    $option('wc_facebook_product_catalog_id','PRIVATE-998877');
    $option('wf_feed_summer',['feedrules'=>['provider'=>'google','filename'=>'PRIVATE NAME','mattributes'=>['title','id'],'type'=>['attribute','attribute'],
        'attributes'=>['title','wf_cattr_gtin'],'prefix'=>['','P-'],'suffix'=>['',''],'feedLanguage'=>'fr','is_variations'=>'n']]);
    // Redirects: a candidate and a row of a disabled group; one Rank Math row with an exact, a regex and an exact pattern.
    $option('redirection_options',['flag_case'=>false]);
    $sql("INSERT INTO shop_x_redirection_groups VALUES (1,'enabled'),(2,'disabled')");
    $sql("INSERT INTO shop_x_redirection_items VALUES (5,1,'enabled',0,'url','','url',302,'/old-5','/new'),(9,2,'enabled',0,'url','','url',302,'/old-9','/new')");
    $sql($wpdb->prepare("INSERT INTO shop_x_rank_math_redirections VALUES (27,%s,'active','/new',302)",
        serialize([['pattern'=>'a','comparison'=>'exact'],['pattern'=>'b.*','comparison'=>'regex'],['pattern'=>'/c','comparison'=>'exact']])));
    // Search listings: explicit values are the only text a reader sends.
    $pmeta(3,'_yoast_wpseo_title','Shirt listing'); $pmeta(3,'_yoast_wpseo_canonical','https://PRIVATE.example/canonical');
    $pmeta(4,'rank_math_title','About listing'); $pmeta(4,'rank_math_robots',serialize(['noindex']));
    $sql("INSERT INTO shop_x_terms VALUES (9,'Shirts','shirts'),(12,'PRIVATE TERM','chemises')");
    $sql("INSERT INTO shop_x_term_taxonomy VALUES (9,9,'product_cat','PRIVATE CATEGORY'),(12,12,'product_cat','PRIVATE CATEGORY')");
    $option('wpseo_taxonomy_meta',['product_cat'=>[9=>['wpseo_desc'=>'Shirts listing']]]);
    // WPML: product 6 translates product 3, category 12 translates category 9; one string, one secondary price, the settings.
    $post(6,'product',0,'PRIVATE TRANSLATED TITLE');
    $sql("INSERT INTO shop_x_icl_translations VALUES (1,'post_product',3,91,'en',NULL),(7,'post_product',6,91,'fr','en'),(4,'tax_product_cat',9,2,'en',NULL),(8,'tax_product_cat',12,2,'fr','en')");
    $sql("INSERT INTO shop_x_icl_strings VALUES (7,'PRIVATE STRING')"); $sql("INSERT INTO shop_x_icl_languages VALUES ('fr','fr_CA')");
    $pmeta(6,'_regular_price_EUR','PRIVATE AMOUNT');
    $option('icl_sitepress_settings',['default_language'=>'en','language_negotiation_type'=>3]);
    $option('_wcml_settings',['enable_multi_currency'=>1,'currency_options'=>['USD'=>['rate'=>'PRIVATE RATE']]]);
    $plugins=['customer-reviews-woocommerce/ivole.php'=>['Version'=>'5.80.0'],'woo-photo-reviews/woo-photo-reviews.php'=>['Version'=>'1.3.0'],
        'yith-woocommerce-advanced-reviews/init.php'=>['Version'=>'2.0.0'],'woocommerce-product-reviews-pro/woocommerce-product-reviews-pro.php'=>['Version'=>'1.20.0'],
        'facebook-for-woocommerce/facebook-for-woocommerce.php'=>['Version'=>'3.5.0']];
    $active=['duracelltomi-google-tag-manager/duracelltomi-google-tag-manager-for-wordpress.php','google-listings-and-ads/google-listings-and-ads.php'];

    $read=static function (array $request): array {
        $res=\Merqa\Migrator\page(new WP_REST_Request($request));
        check($res instanceof WP_REST_Response,$request['module'].'/'.$request['source'].' refused: '.($res->code??''));
        echo json_encode($res->data,JSON_THROW_ON_ERROR|JSON_UNESCAPED_SLASHES),"\n";
        return $res->data['page'];
    };
    foreach ([['redirects','redirection',1],['redirects','rank-math-redirections',2],['search-listings','yoast',1],['search-listings','rank-math',1],
        ['translations','wpml',4],['review-details','cusrev',2],['review-details','villatheme',50],['review-details','yith',3],['review-details','site-reviews',1],
        ['review-details','reviews-pro',50],['tracking-ids','plugins',50],['google-offer-ids','plugins',50]] as [$module,$source,$first]) {
        $base=['source_id'=>'77777777-7777-4777-8777-777777777777','run'=>'88888888-8888-4888-8888-888888888888','module'=>$module,'source'=>$source,
            'scopes'=>['imports.read','imports.write']];
        // Discovery fixes the bounds; the platform then starts again at zero.
        $found=$read($base+['after'=>0,'upper'=>null,'first'=>1]);
        $bounds=array_intersect_key($found,['upper'=>0,'term_upper'=>0,'wpml_bounds'=>0]);
        if ($source === 'cusrev') $read($base+['after'=>0,'first'=>50,'open_review_titles'=>true]+$bounds);
        $after=$position=0;
        for ($pages=0;;$pages++) {
            check($pages<40,'the reader did not finish '.$source);
            $page=$read($base+['after'=>$after,'first'=>$first]+$bounds+($position ? ['position'=>$position] : []));
            if ($page['done']) break;
            // Position zero means the object at "after" is exhausted, which follows every slot of it.
            $next=[$page['after'],$page['position']??0];
            check([$next[0],$next[1] ?: PHP_INT_MAX]>[$after,$position ?: ($pages ? PHP_INT_MAX : 0)],'the cursor did not advance');
            [$after,$position]=$next;
        }
    }
} finally { unlink($db); }

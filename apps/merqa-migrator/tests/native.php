<?php
if (PHP_SAPI !== 'cli') exit;
define('ABSPATH', __DIR__);
define('ARRAY_A','ARRAY_A');
require __DIR__.'/SourceFixture.php';
require dirname(__DIR__).'/includes/Export.php';
use Merqa\Migrator\Export;
function get_permalink($id) { return "https://woo.test/custom/$id/?lang=en"; }
function get_term_link($id,$tax) { return "https://woo.test/shop/$tax/$id/"; }
function wp_get_upload_dir() { return ['baseurl'=>'https://woo.test/uploads']; }
function wp_get_attachment_url($id) { return "https://woo.test/uploads/$id.jpg"; }
function get_option($key,$default=false) { global $hpos; return $key === 'woocommerce_custom_orders_table_enabled' ? $hpos : $default; }
$database=tempnam(sys_get_temp_dir(),'merqa-native');
try {
    $wpdb=new SourceFixture($database);
    $read=static function ($kind,$cursor=0) use ($wpdb) {
        $wpdb->readOnly=true;
        try { return Export::read($kind,$cursor,1)['items']; }
        finally { $wpdb->readOnly=false; }
    };
    $sql=static fn($q)=>$wpdb->get_results(str_replace('@','shop_x_',$q),ARRAY_A);
    foreach ([
        'posts(ID INTEGER PRIMARY KEY,post_type,post_status,post_password,post_title,post_name,post_content,post_excerpt,post_parent INTEGER,post_date_gmt,post_mime_type)',
        'postmeta(meta_id INTEGER PRIMARY KEY,post_id INTEGER,meta_key,meta_value)',
        'woocommerce_attribute_taxonomies(attribute_name,attribute_label,attribute_orderby)',
        'terms(term_id INTEGER PRIMARY KEY,name,slug)',
        'term_taxonomy(term_taxonomy_id INTEGER PRIMARY KEY,term_id INTEGER,taxonomy,parent,description)',
        'term_relationships(object_id INTEGER,term_taxonomy_id INTEGER)',
        'termmeta(meta_id INTEGER PRIMARY KEY,term_id INTEGER,meta_key,meta_value)',
        'users(ID INTEGER PRIMARY KEY,user_email,display_name,user_registered,user_pass)',
        'usermeta(umeta_id INTEGER PRIMARY KEY,user_id INTEGER,meta_key,meta_value)',
        'comments(comment_ID INTEGER PRIMARY KEY,comment_post_ID INTEGER,comment_content,comment_date_gmt,comment_parent,comment_type,comment_approved,comment_author_IP)',
        'commentmeta(meta_id INTEGER PRIMARY KEY,comment_id INTEGER,meta_key,meta_value)',
        'woocommerce_order_items(order_item_id INTEGER PRIMARY KEY,order_id INTEGER,order_item_type,order_item_name)',
        'woocommerce_order_itemmeta(meta_id INTEGER PRIMARY KEY,order_item_id INTEGER,meta_key,meta_value)'
    ] as $ddl) $sql('CREATE TABLE @'.$ddl);
    foreach ([1=>'product',2=>'product_variation',3=>'page',4=>'attachment',5=>'shop_order',6=>'attachment',7=>'post',8=>'shop_order_refund'] as $id=>$kind) {
        $parent = [2=>1,4=>1,8=>5][$id] ?? 0;
        $status = [4=>'inherit',5=>'wc-completed',6=>'private'][$id] ?? 'publish';
        $sql("INSERT INTO @posts VALUES ($id,'$kind','$status','','Title','slug','Content','Excerpt',$parent,'2020-01-01 00:00:00','image/jpeg')");
    }
    $sql("INSERT INTO @terms VALUES (1,'Variable','variable'),(2,'Clothing','clothing'),(3,'Green','green'),(4,'Brand','brand'),(5,'Gift','gift')");
    $sql("INSERT INTO @term_taxonomy VALUES (1,1,'product_type',0,''),(2,2,'product_cat',0,'Description'),(3,3,'pa_color',0,''),(4,4,'product_brand',0,''),(5,5,'product_tag',0,'')");
    $sql('INSERT INTO @term_relationships VALUES (1,1),(1,2),(1,3),(1,4),(1,5)');
    $sql("INSERT INTO @postmeta(post_id,meta_key,meta_value) VALUES
        (1,'_sku','SKU1'),(1,'_regular_price','12.00'),(1,'_sale_price','9.90'),(1,'_stock','4'),(1,'rank_math_title','Listing'),(1,'_thumbnail_id','4'),(2,'attribute_size','M'),(4,'_wp_attached_file','4.jpg'),(4,'_wp_attachment_image_alt','Cotton'),
        (5,'_order_total','12.00'),(5,'_order_currency','EUR'),(5,'_transaction_id','SECRET'),(8,'_refund_amount','2.00')");
    $sql("INSERT INTO @users VALUES (1,'customer','Buyer','2020-01-01 00:00:00','SECRET'),(2,'admin','Admin','2020','SECRET')");
    $sql("INSERT INTO @usermeta(user_id,meta_key,meta_value) VALUES (1,'@capabilities','a:1:{s:8:\"customer\";b:1;}'),(1,'session_tokens','SECRET'),(1,'billing_city','Berlin'),(2,'@capabilities','a:1:{s:13:\"administrator\";b:1;}')");
    $sql("INSERT INTO @comments VALUES (1,1,'Excellent','2020-01-02 00:00:00',0,'review','1','SECRET')");
    $sql("INSERT INTO @commentmeta(comment_id,meta_key,meta_value) VALUES (1,'rating','5')");
    $sql("INSERT INTO @woocommerce_order_items VALUES (1,5,'line_item','Shirt'),(2,5,'shipping','Mail'),(3,5,'tax','VAT'),(4,5,'coupon','Winter')");
    $sql("INSERT INTO @woocommerce_order_itemmeta(order_item_id,meta_key,meta_value) VALUES (1,'_qty','2'),(1,'token','SECRET'),(2,'cost','1.99'),(3,'tax_amount','2.00'),(4,'discount_amount','3.00')");
    $sql("INSERT INTO @termmeta(term_id,meta_key,meta_value) VALUES (2,'thumbnail_id','4')");
    $sql("INSERT INTO @posts VALUES (9,'attachment','inherit','','Unreferenced','','','',1,'','image/jpeg'),
        (10,'post','private','','SECRET','','','',0,'',''),(11,'attachment','inherit','','Gallery','','','',0,'','image/jpeg'),
        (12,'attachment','inherit','','Guide','','','',0,'','application/pdf')");
    $sql("INSERT INTO @postmeta(post_id,meta_key,meta_value) VALUES (1,'_product_image_gallery','11,6'),(11,'_wp_attached_file','gallery.jpg'),(12,'_wp_attached_file','guide.pdf')");
    $sql("UPDATE @posts SET post_content='<a href=\"https://woo.test/uploads/guide.pdf\">Guide</a>' WHERE ID=7");
    $sql("INSERT INTO @woocommerce_attribute_taxonomies VALUES ('color','Colour','menu_order')");
    $sql("INSERT INTO @termmeta(term_id,meta_key,meta_value) VALUES (3,'order','8')");
    $attrs=serialize(['pa_color'=>['name'=>'pa_color','position'=>0,'is_variation'=>1,'is_taxonomy'=>1],
        'size'=>['name'=>'Size','value'=>'S | M','position'=>1,'is_variation'=>1,'is_taxonomy'=>0],
        'fabric'=>['name'=>'Fabric','value'=>'Cotton | Linen','is_visible'=>1,'is_variation'=>0,'is_taxonomy'=>0]]);
    $sql("INSERT INTO @postmeta(post_id,meta_key,meta_value) VALUES (1,'_product_attributes','$attrs'),(2,'attribute_pa_color','green')");
    $color=$read('terms',2)[0];
    check($color['taxonomy_label']==='Colour' && $color['taxonomy_orderby']==='menu_order' && $color['term_order']===8,'attribute metadata');
    $product=$read('products')[0];
    check($product['sku']==='SKU1' && $product['type']==='variable' && $product['path']==='/custom/1/?lang=en','variable product');
    check($product['regular_price']==='12.00' && $product['sale_price']==='9.90' && $product['stock']==='4' && $product['seo']['rank_math_title']==='Listing','product fields');
    check(array_keys($product['terms'])===['product_cat','pa_color','product_brand','product_tag'],'product taxonomies');
    check($read('terms',2)[0]['taxonomy']==='pa_color' && $read('terms')[0]['image_id']===4,'taxonomy option and cover');
    check(!$read('content',7),'private post excluded');
    $sql('ALTER TABLE @posts ADD COLUMN menu_order INTEGER DEFAULT 0');
    $sql("INSERT INTO @posts(ID,post_type,post_parent,post_status,post_password,menu_order) VALUES (19,'product_variation',1,'publish','',-1),(20,'product_variation',1,'publish','',-1)");
    check($read('variations')[0]['id']==19 && $read('variations',19)[0]['id']==20 && $read('variations',20)[0]['id']==2,'variation cursor follows menu order, then ID');
    $sql('DELETE FROM @posts WHERE ID IN (19,20)');
    check($read('variations')[0]['options']['size']==='M','variation');
    check($read('terms')[0]['path']==='/shop/product_cat/2/','category permalink');
    check($read('content')[0]['id']==3 && $read('content',3)[0]['id']==7,'content cursor');
    check($read('media')[0]['filename']==='4.jpg' && $read('media',4)[0]['id']==11 && $read('media',11)[0]['filename']==='guide.pdf' && !$read('media',12),'media visibility');
    $customer=$read('customers')[0];
    check($customer['billing']['city']==='Berlin' && !$read('customers',1) && !str_contains(json_encode($customer),'SECRET'),'customer allowlist');
    $review=$read('reviews')[0];
    check($review['rating']==5 && !str_contains(json_encode($review),'SECRET'),'native review');
    $hpos='no';
    $order=$read('orders')[0];
    check($order['total']==='12.00' && $order['items'][0]['qty']==='2' && $order['refunds'][0]['amount']==='2.00' && !str_contains(json_encode($order),'SECRET'),'CPT order');
    check($order['items'][1]['cost']==='1.99' && $order['items'][2]['tax_amount']==='2.00' && $order['items'][3]['discount_amount']==='3.00','order lines');
    $sql('CREATE TABLE @wc_orders(id INTEGER PRIMARY KEY,type,status,currency,total_amount,customer_id,date_created_gmt,parent_order_id,transaction_id,tax_amount)');
    $sql("INSERT INTO @wc_orders VALUES (5,'shop_order','wc-completed','USD','17.00',1,'2020-01-01 00:00:00',0,'SECRET','2.00')");
    $sql('CREATE TABLE @wc_order_operational_data(order_id INTEGER PRIMARY KEY,date_completed_gmt,discount_total_amount,discount_tax_amount,shipping_total_amount,shipping_tax_amount)');
    $sql('CREATE TABLE @wc_orders_meta(id INTEGER PRIMARY KEY,order_id INTEGER,meta_key,meta_value)');
    $sql('CREATE TABLE @wc_order_addresses(id INTEGER PRIMARY KEY,order_id INTEGER,address_type,first_name,last_name,company,address_1,address_2,city,state,postcode,country,email,phone)');
    $sql("INSERT INTO @wc_orders VALUES (8,'shop_order_refund','wc-completed','USD','-2.00',1,'2020-01-02 00:00:00',5,'SECRET',null)");
    $sql("INSERT INTO @wc_order_operational_data VALUES (5,'2020-12-10 00:00:00','3.00','0.15','1.99','0.29')");
    $sql("INSERT INTO @wc_order_addresses(id,order_id,address_type,city) VALUES (1,5,'shipping','Paris')");
    check($read('orders')[0]['currency']==='EUR','CPT authoritative despite backup tables');
    $hpos='yes';
    $order=$read('orders')[0];
    check($order['shipping']['city']==='Paris' && $order['completed_at']==='2020-12-10 00:00:00' && $order['refunds'][0]['amount']==='2.00','HPOS details');
    check($order['total']==='17.00' && $order['currency']==='USD' && !str_contains(json_encode($order),'SECRET'),'HPOS order');
    $sql('CREATE TABLE @rank_math_redirections(id INTEGER PRIMARY KEY,sources text,status text,url_to text,header_code int)');
    $patterns=serialize([['pattern'=>'old-shirt','comparison'=>'exact'],['pattern'=>'old-shirt-sale','comparison'=>'exact']]);
    $sql("INSERT INTO @rank_math_redirections VALUES(27,'$patterns','active','/sale/',301)");
    $first=$read('rankmath_redirects');
    $second=$read('rankmath_redirects',$first[0]['id']);
    check($first[0]['from']==='/old-shirt' && $second[0]['from']==='/old-shirt-sale' && !$read('rankmath_redirects',$second[0]['id']),'Rank Math export paginates inside a rule');
    if (($argv[1]??'')==='--export') {
        $wpdb->readOnly=true;
        $resources=[];
        foreach (array_keys(Export::READERS) as $kind) $resources[$kind]=Export::read($kind,0,50)['items'];
        echo json_encode($resources,JSON_THROW_ON_ERROR);
    }
} finally { unlink($database); }

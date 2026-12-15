<?php
namespace Merqa\Migrator;
defined('ABSPATH') || exit;
require_once __DIR__.'/Customers.php';

final class Orders
{
    private const ITEM_META=[
        'line_item'=>['_product_id','_variation_id','_qty','_tax_class','_line_subtotal','_line_total','_line_tax','_line_subtotal_tax','_line_tax_data'],
        'shipping'=>['method_id','instance_id','cost','total_tax','taxes'],
        'tax'=>['rate_id','label','compound','tax_amount','shipping_tax_amount','rate_percent'],
        'coupon'=>['discount_amount','discount_amount_tax'],
        'fee'=>['_fee_amount','_line_total','_line_tax','_tax_class','_line_tax_data'],
    ];

    private static function items(int $order): array
    {
        global $wpdb;
        $cursor=0;
        $items=[];
        do {
            $rows=Export::rows("SELECT order_item_id AS id,order_item_type AS type,order_item_name AS name
                FROM {$wpdb->prefix}woocommerce_order_items WHERE order_id=%d AND order_item_id>%d
                AND order_item_type IN ('line_item','shipping','tax','coupon','fee') ORDER BY order_item_id LIMIT 100",$order,$cursor);
            foreach ($rows as $item) {
                $cursor=(int)$item['id'];
                $meta=Export::meta($wpdb->prefix.'woocommerce_order_itemmeta','order_item_id',$cursor,self::ITEM_META[$item['type']]);
                foreach ($meta as $key=>$value) $item[ltrim($key,'_')]=$value;
                $items[]=$item;
            }
        } while (count($rows)===100);
        return $items;
    }

    private static function refunds(int $order,bool $hpos): array
    {
        global $wpdb;
        $cursor=0;
        $refunds=[];
        do {
            $sql=$hpos ? "SELECT id,total_amount AS amount,date_created_gmt AS created_at FROM {$wpdb->prefix}wc_orders WHERE parent_order_id=%d AND id>%d
                AND type='shop_order_refund' ORDER BY id LIMIT 100"
                : "SELECT ID AS id,post_date_gmt AS created_at FROM $wpdb->posts WHERE post_parent=%d AND ID>%d AND post_type='shop_order_refund' ORDER BY ID LIMIT 100";
            $rows=Export::rows($sql,$order,$cursor);
            foreach ($rows as $refund) {
                $cursor=(int)$refund['id'];
                $amount=$hpos ? $refund['amount'] : (Export::meta($wpdb->postmeta,'post_id',$cursor,['_refund_amount'])['_refund_amount'] ?? null);
                $refunds[]=['id'=>$cursor,'created_at'=>$refund['created_at'],'amount'=>$amount===null ? null : ltrim($amount,'-')];
            }
        } while (count($rows)===100);
        return $refunds;
    }

    public static function rows(string $kind,int $cursor,int $size): array
    {
        global $wpdb;
        $setting=get_option('woocommerce_custom_orders_table_enabled',null);
        $hpos=$setting==='yes';
        if ($setting===null) {
            $table=$wpdb->prefix.'wc_orders';
            $hpos=(bool)Export::rows('SHOW TABLES LIKE %s',$wpdb->esc_like($table));
        }
        $rows=$hpos ? Export::rows("SELECT o.id,o.status,o.currency,o.total_amount AS total,o.customer_id,
                o.date_created_gmt AS created_at,d.date_completed_gmt AS completed_at,o.tax_amount AS total_tax,
                d.discount_total_amount AS discount_total,d.discount_tax_amount AS discount_tax,
                d.shipping_total_amount AS shipping_total,d.shipping_tax_amount AS shipping_tax FROM {$wpdb->prefix}wc_orders o
                LEFT JOIN {$wpdb->prefix}wc_order_operational_data d ON d.order_id=o.id
                WHERE o.id>%d AND o.type='shop_order' ORDER BY o.id LIMIT %d",$cursor,$size)
            : Export::rows("SELECT ID AS id,post_status AS status,post_date_gmt AS created_at FROM $wpdb->posts
                WHERE ID>%d AND post_type='shop_order' ORDER BY ID LIMIT %d",$cursor,$size);
        foreach ($rows as &$row) {
            $id=(int)$row['id'];
            if ($hpos) {
                $meta=Export::meta($wpdb->prefix.'wc_orders_meta','order_id',$id,['_order_number','_order_number_formatted']);
                $row+=['billing'=>[],'shipping'=>[]];
                $fields=implode(',',Customers::ADDRESS);
                foreach (Export::rows("SELECT address_type,email,$fields FROM {$wpdb->prefix}wc_order_addresses
                    WHERE order_id=%d AND address_type IN ('billing','shipping') ORDER BY id LIMIT 2",$id) as $address) {
                    $type=$address['address_type'];
                    unset($address['address_type']);
                    $row[$type]=$address;
                }
            } else {
                $meta=Export::meta($wpdb->postmeta,'post_id',$id,['_order_number','_order_number_formatted','_order_total','_order_currency',
                    '_order_tax','_order_shipping_tax','_order_shipping','_cart_discount','_cart_discount_tax',
                    '_customer_user','_date_completed','_completed_date',...Customers::addressKeys('_')]);
                $row+=Customers::addresses($meta,'_');
                $row['currency']=$meta['_order_currency'] ?? null;
                $row['total']=$meta['_order_total'] ?? null;
                foreach (['item_tax'=>'_order_tax','shipping_tax'=>'_order_shipping_tax','shipping_total'=>'_order_shipping',
                    'discount_total'=>'_cart_discount','discount_tax'=>'_cart_discount_tax'] as $name=>$key) $row[$name]=$meta[$key] ?? null;
                $row['customer_id']=(int)($meta['_customer_user'] ?? 0);
                $row['completed_at']=isset($meta['_date_completed']) ? gmdate('Y-m-d H:i:s',(int)$meta['_date_completed']) : ($meta['_completed_date'] ?? null);
            }
            $row['number']=$meta['_order_number_formatted'] ?? $meta['_order_number'] ?? (string)$id;
            $row['items']=self::items($id);
            $row['refunds']=self::refunds($id,$hpos);
        }
        return $rows;
    }
}

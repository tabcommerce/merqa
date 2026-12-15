<?php
namespace Merqa\Migrator;
defined('ABSPATH') || exit;

final class Catalog
{
    private const FIELDS=['sku','price','regular_price','sale_price','weight','length','width','height','virtual','downloadable',
        'tax_status','tax_class','stock_status','manage_stock','stock','backorders','low_stock_amount'];

    private static function terms(int $cursor,int $size): array
    {
        global $wpdb;
        $rows=Export::rows("SELECT tt.term_taxonomy_id AS id,t.term_id,t.name,t.slug,tt.taxonomy,tt.description,tt.parent
            FROM $wpdb->term_taxonomy tt JOIN $wpdb->terms t ON t.term_id=tt.term_id
            WHERE tt.term_taxonomy_id>%d AND (tt.taxonomy IN ('product_cat','product_brand','product_tag') OR SUBSTR(tt.taxonomy,1,3)='pa_')
            ORDER BY tt.term_taxonomy_id LIMIT %d",$cursor,$size);
        $attributes=[];
        foreach ($rows as &$row) {
            $tax=$row['taxonomy'];
            if (str_starts_with($tax,'pa_')) {
                $attributes[$tax]??=Export::rows("SELECT attribute_label AS taxonomy_label,attribute_orderby AS taxonomy_orderby
                    FROM {$wpdb->prefix}woocommerce_attribute_taxonomies WHERE attribute_name=%s LIMIT 1",substr($tax,3))[0]
                    ?? ['taxonomy_label'=>'','taxonomy_orderby'=>''];
                $row+=$attributes[$tax];
            }
            $id=(int)$row['term_id'];
            $row['path']=Export::path(get_term_link($id,$row['taxonomy']));
            $meta=Export::meta($wpdb->termmeta,'term_id',$id,['thumbnail_id','order']);
            $row['image_id']=(int)($meta['thumbnail_id'] ?? 0);
            if (isset($attributes[$tax])) $row['term_order']=(int)($meta['order'] ?? 0);
        }
        return $rows;
    }

    public static function rows(string $kind,int $cursor,int $size): array
    {
        global $wpdb;
        if ($kind==='terms') return self::terms($cursor,$size);
        $fields="ID AS id,post_parent AS parent_id,post_title AS title,post_content AS description,
            post_excerpt AS short_description,post_name AS slug,post_status,post_password='' AS unprotected";
        if ($kind==='variations') {
            // Woo checks the lowest menu order first. The cursor is still the last source ID.
            $rows=Export::rows("SELECT $fields,menu_order FROM $wpdb->posts
                WHERE post_type='product_variation' AND post_status NOT IN ('trash','auto-draft')
                AND (%d=0 OR (menu_order,ID)>(SELECT menu_order,ID FROM $wpdb->posts WHERE ID=%d))
                ORDER BY menu_order,ID LIMIT %d",$cursor,$cursor,$size);
        } else {
            $rows=Export::rows("SELECT $fields FROM $wpdb->posts
                WHERE ID>%d AND post_type='product' AND post_status NOT IN ('trash','auto-draft')
                ORDER BY ID LIMIT %d",$cursor,$size);
        }
        foreach ($rows as &$row) {
            $id=(int)$row['id'];
            $keys=array_map(static fn($field)=>'_'.$field,self::FIELDS);
            $meta=Export::meta($wpdb->postmeta,'post_id',$id,[...$keys,...Export::SEO,'_product_attributes','_thumbnail_id','_product_image_gallery','_default_attributes']);
            foreach (self::FIELDS as $field) $row[$field]=$meta['_'.$field] ?? null;
            $row['path']=$row['post_status']==='publish' && $row['unprotected'] ? Export::path(get_permalink($id)) : null;
            unset($row['unprotected']);
            $row['seo']=array_intersect_key($meta,array_flip(Export::SEO));
            $row['attributes']=Export::decoded($meta['_product_attributes'] ?? null);
            $row['default_attributes']=Export::decoded($meta['_default_attributes'] ?? null);
            $row['image_id']=(int)($meta['_thumbnail_id'] ?? 0);
            $row['gallery_ids']=array_values(array_filter(array_map('intval',explode(',',$meta['_product_image_gallery'] ?? ''))));
            $row['type']=$kind==='products'?'simple':'variation';
            $row['terms']=[];
            $row['visibility']=[];
            $after=0;
            do {
                $terms=Export::rows("SELECT tt.term_taxonomy_id AS id,tt.taxonomy,t.slug FROM {$wpdb->prefix}term_relationships r
                    JOIN $wpdb->term_taxonomy tt ON tt.term_taxonomy_id=r.term_taxonomy_id JOIN $wpdb->terms t ON t.term_id=tt.term_id
                    WHERE r.object_id=%d AND tt.term_taxonomy_id>%d ORDER BY tt.term_taxonomy_id LIMIT 100",$id,$after);
                foreach ($terms as $term) {
                    $after=(int)$term['id'];
                    if ($term['taxonomy']==='product_type') $row['type']=$term['slug'];
                    elseif ($term['taxonomy']==='product_visibility') $row['visibility'][]=$term['slug'];
                    elseif (in_array($term['taxonomy'],['product_cat','product_tag','product_brand'],true) || str_starts_with($term['taxonomy'],'pa_'))
                        $row['terms'][$term['taxonomy']][]=$after;
                }
            } while (count($terms)===100);
            if ($kind==='variations') {
                $row['options']=[];
                $after=0;
                do {
                    $options=Export::rows("SELECT meta_id,meta_key,meta_value FROM $wpdb->postmeta WHERE post_id=%d AND meta_id>%d
                        AND meta_key LIKE %s ORDER BY meta_id LIMIT 100",$id,$after,$wpdb->esc_like('attribute_').'%');
                    foreach ($options as $option) {
                        $after=(int)$option['meta_id'];
                        $row['options'][substr($option['meta_key'],10)]=$option['meta_value'];
                    }
                } while (count($options)===100);
            }
        }
        return $rows;
    }
}

CREATE TABLE customers (id int AUTO_INCREMENT PRIMARY KEY, name varchar(100) NOT NULL, email varchar(200) NULL,
                        created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP);
INSERT INTO customers (name, email) VALUES ('Ana', NULL), ('Ben', 'ben@example.com'), ('Čedo', 'cedo@example.com');
CREATE TABLE orders (id int AUTO_INCREMENT PRIMARY KEY, customer_id int NOT NULL, total decimal(10, 2) NOT NULL,
                     FOREIGN KEY (customer_id) REFERENCES customers (id));
INSERT INTO orders (customer_id, total) VALUES (1, 10.50), (2, 99.00);
